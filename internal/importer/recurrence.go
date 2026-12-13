package importer

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/marcus/tasks/internal/recur"
	"github.com/marcus/tasks/internal/temporal"
)

// rule is a repeat in the vocabulary iCalendar and EventKit share. Every
// format that carries a structured repeat reads into it, so there is one
// mapping onto the engine's recurrence and one statement of what it loses.
type rule struct {
	frequency      string // daily, weekly, monthly, yearly; anything else is unmapped
	interval       int
	byDay          []ruleDay
	byMonthDay     []int
	byMonth        []int
	bySetPos       []int
	other          []string // parts with no engine equivalent, as the source wrote them
	weekStart      string   // two-letter day, "" for the Monday default
	count          int
	until          string // YYYY-MM-DD, "" when the repeat has no end date
	fromCompletion bool
}

// ruleDay is a weekday with an optional position ("2TU", "-1FR").
type ruleDay struct {
	ordinal int
	day     string // mon..sun
}

// maxRuleBytes is the longest rule text that is read at all. A real rule is
// a few dozen bytes; splitting an enormous one into its parts would cost
// many times its size before any part could be judged.
const maxRuleBytes = 1024

var ruleWeekdays = map[string]string{
	"MO": "mon", "TU": "tue", "WE": "wed", "TH": "thu", "FR": "fri", "SA": "sat", "SU": "sun",
}

// parseRRule reads an RFC 5545 recurrence rule value such as
// "FREQ=WEEKLY;INTERVAL=2;BYDAY=MO,WE". A part it cannot read is kept in
// `other`, which makes the rule unmappable rather than silently simpler.
func parseRRule(value string) (rule, error) {
	if len(value) > maxRuleBytes {
		return rule{}, fmt.Errorf("the rule is %d bytes long, and a repeat rule is far shorter", len(value))
	}
	parsed := rule{interval: 1}
	for _, part := range strings.Split(strings.TrimSpace(value), ";") {
		if part == "" {
			continue
		}
		name, text, found := strings.Cut(part, "=")
		if !found {
			return rule{}, fmt.Errorf("recurrence part %q has no value", part)
		}
		name = strings.ToUpper(strings.TrimSpace(name))
		text = strings.TrimSpace(text)
		switch name {
		case "FREQ":
			parsed.frequency = strings.ToLower(text)
		case "INTERVAL":
			interval, err := strconv.Atoi(text)
			if err != nil || interval < 1 {
				return rule{}, fmt.Errorf("recurrence interval %q is not a positive number", text)
			}
			parsed.interval = interval
		case "COUNT":
			count, err := strconv.Atoi(text)
			if err != nil || count < 1 {
				return rule{}, fmt.Errorf("recurrence count %q is not a positive number", text)
			}
			parsed.count = count
		case "UNTIL":
			if len(text) < 8 {
				return rule{}, fmt.Errorf("recurrence end %q is not a date", text)
			}
			date, ok := temporal.ParseDate(text[0:4] + "-" + text[4:6] + "-" + text[6:8])
			if !ok {
				return rule{}, fmt.Errorf("recurrence end %q is not a date", text)
			}
			parsed.until = date.ISO()
		case "BYDAY":
			for _, entry := range strings.Split(text, ",") {
				entry = strings.ToUpper(strings.TrimSpace(entry))
				if len(entry) < 2 {
					return rule{}, fmt.Errorf("recurrence weekday %q is not a day", entry)
				}
				day, known := ruleWeekdays[entry[len(entry)-2:]]
				if !known {
					return rule{}, fmt.Errorf("recurrence weekday %q is not a day", entry)
				}
				ordinal := 0
				if prefix := entry[:len(entry)-2]; prefix != "" {
					number, err := strconv.Atoi(prefix)
					if err != nil || number == 0 {
						return rule{}, fmt.Errorf("recurrence weekday %q is not a day", entry)
					}
					ordinal = number
				}
				parsed.byDay = append(parsed.byDay, ruleDay{ordinal: ordinal, day: day})
			}
		case "BYMONTHDAY", "BYMONTH", "BYSETPOS":
			for _, entry := range strings.Split(text, ",") {
				number, err := strconv.Atoi(strings.TrimSpace(entry))
				if err != nil || number == 0 {
					return rule{}, fmt.Errorf("recurrence part %q is not a list of numbers", part)
				}
				switch name {
				case "BYMONTHDAY":
					parsed.byMonthDay = append(parsed.byMonthDay, number)
				case "BYMONTH":
					parsed.byMonth = append(parsed.byMonth, number)
				default:
					parsed.bySetPos = append(parsed.bySetPos, number)
				}
			}
		case "WKST":
			parsed.weekStart = strings.ToUpper(text)
		default:
			parsed.other = append(parsed.other, part)
		}
	}
	if parsed.frequency == "" {
		return rule{}, fmt.Errorf("recurrence rule %q has no FREQ", value)
	}
	return parsed, nil
}

// cookie maps a rule onto the engine's stored recurrence. It returns the
// canonical value only when the engine has an EXACT equivalent; otherwise it
// returns "" and the reason, in words a person can act on.
//
// A fixed schedule maps to a catch-up interval (`++`) or a calendar schedule:
// both stay on the source's grid and land on the next date still ahead, which
// is what a repeating reminder does when it is completed late.
func (r rule) cookie() (string, string) {
	if len(r.other) > 0 {
		return "", "it uses " + strings.Join(r.other, ", ") + ", which cannot be kept as a repeat"
	}
	interval := ""
	if r.interval != 1 {
		interval = strconv.Itoa(r.interval)
	}
	unit := map[string]string{"daily": "d", "weekly": "w", "monthly": "m", "yearly": "y"}[r.frequency]
	if unit == "" {
		return "", "repeats are kept by day, week, month or year, not " + r.frequency
	}
	plain := len(r.byDay) == 0 && len(r.byMonthDay) == 0 && len(r.byMonth) == 0 && len(r.bySetPos) == 0
	if r.fromCompletion {
		if !plain {
			return "", "a repeat counted from completion can only be a plain interval"
		}
		return ".+" + strconv.Itoa(r.interval) + unit, ""
	}
	if plain {
		return "++" + strconv.Itoa(r.interval) + unit, ""
	}

	switch r.frequency {
	case "daily":
		// "Every day, but only on these weekdays" is the weekly schedule on
		// those days. Any other limit on a daily repeat has no equivalent.
		if r.interval != 1 || len(r.byMonthDay) > 0 || len(r.byMonth) > 0 || len(r.bySetPos) > 0 {
			return "", "a daily repeat limited to certain days has no equivalent"
		}
		days := []string{}
		for _, entry := range r.byDay {
			if entry.ordinal != 0 {
				return "", "a daily repeat cannot number its weekdays"
			}
			days = append(days, entry.day)
		}
		return "w:" + strings.Join(days, ","), ""
	case "weekly":
		if len(r.byMonthDay) > 0 || len(r.byMonth) > 0 || len(r.bySetPos) > 0 {
			return "", "a weekly repeat limited by month or position has no equivalent"
		}
		days := []string{}
		for _, entry := range r.byDay {
			if entry.ordinal != 0 {
				return "", "a weekly repeat cannot number its weekdays"
			}
			days = append(days, entry.day)
		}
		if r.interval > 1 && len(days) > 1 && r.weekStart != "" && r.weekStart != "MO" {
			return "", "its weeks start on " + r.weekStart + ", and multi-week repeats are counted from Monday"
		}
		return interval + "w:" + strings.Join(days, ","), ""
	case "monthly":
		if len(r.byMonth) > 0 {
			return "", "a monthly repeat limited to certain months has no equivalent"
		}
		specs, reason := r.monthSpecs()
		if reason != "" {
			return "", reason
		}
		return interval + "m:" + strings.Join(specs, ","), ""
	default:
		if len(r.byMonth) == 0 {
			return "", "a yearly repeat must name its month"
		}
		specs, reason := r.monthSpecs()
		if reason != "" {
			return "", reason
		}
		if len(specs) == 0 {
			return "", "a yearly repeat must name a day or a numbered weekday"
		}
		// Every named month on every named day: BYMONTH=2,3,4;BYMONTHDAY=1 is
		// the 1st of February, March and April.
		bodies := []string{}
		for _, number := range r.byMonth {
			month := fmt.Sprintf("%02d", number)
			for _, spec := range specs {
				if spec == "last" {
					return "", "a yearly repeat on the last day of a month has no equivalent"
				}
				if day, err := strconv.Atoi(spec); err == nil {
					bodies = append(bodies, month+"-"+fmt.Sprintf("%02d", day))
				} else {
					bodies = append(bodies, month+":"+spec)
				}
			}
		}
		return interval + "y:" + strings.Join(bodies, ","), ""
	}
}

// mergedYearly joins several plain yearly rules with one interval into one
// schedule on all their dates, as Reminders and Things give one per date.
func mergedYearly(rules []rule) (string, bool) {
	if len(rules) < 2 {
		return "", false
	}
	bodies := []string{}
	for _, entry := range rules {
		if entry.frequency != "yearly" || entry.interval != rules[0].interval || entry.fromCompletion ||
			entry.until != "" || entry.count > 0 {
			return "", false
		}
		cookie, reason := entry.cookie()
		_, body, found := strings.Cut(cookie, "y:")
		if reason != "" || !found || strings.HasPrefix(cookie, "++") {
			return "", false
		}
		bodies = append(bodies, body)
	}
	interval := ""
	if rules[0].interval != 1 {
		interval = strconv.Itoa(rules[0].interval)
	}
	return interval + "y:" + strings.Join(bodies, ","), true
}

// monthSpecs is the day-of-month half shared by monthly and yearly rules: a
// day number, the last day, or a numbered weekday.
func (r rule) monthSpecs() ([]string, string) {
	specs := []string{}
	for _, day := range r.byMonthDay {
		switch {
		case day == -1:
			specs = append(specs, "last")
		case day < 0:
			return nil, "it counts days back from the end of the month, and only the last day of the month can be kept"
		case day > 31:
			return nil, "day " + strconv.Itoa(day) + " is not a day of the month"
		default:
			specs = append(specs, strconv.Itoa(day))
		}
	}
	position := 0
	switch {
	case len(r.bySetPos) > 1:
		return nil, "it picks several positions in the month, which has no equivalent"
	case len(r.bySetPos) == 1:
		if len(r.byDay) != 1 || len(r.byMonthDay) > 0 {
			return nil, "it picks a position among several days, which has no equivalent"
		}
		position = r.bySetPos[0]
	}
	for _, entry := range r.byDay {
		ordinal := entry.ordinal
		if position != 0 {
			if ordinal != 0 {
				return nil, "it numbers a weekday twice"
			}
			ordinal = position
		}
		switch {
		case ordinal == 0:
			return nil, "a monthly repeat on every " + entry.day + " has no equivalent; a numbered weekday is needed"
		case ordinal == -1:
			specs = append(specs, "last"+entry.day)
		case ordinal < 1 || ordinal > 5:
			return nil, "weekday position " + strconv.Itoa(ordinal) + " has no equivalent; only the 1st to 5th and the last are kept"
		default:
			specs = append(specs, strconv.Itoa(ordinal)+entry.day)
		}
	}
	if len(specs) == 0 {
		return nil, "it names no day"
	}
	return specs, ""
}

// describe is the rule as the source wrote it, for a loss report.
func (r rule) describe() string {
	parts := []string{"FREQ=" + strings.ToUpper(r.frequency)}
	if r.interval != 1 {
		parts = append(parts, "INTERVAL="+strconv.Itoa(r.interval))
	}
	if len(r.byDay) > 0 {
		days := []string{}
		for _, entry := range r.byDay {
			text := strings.ToUpper(entry.day[:2])
			if entry.ordinal != 0 {
				text = strconv.Itoa(entry.ordinal) + text
			}
			days = append(days, text)
		}
		parts = append(parts, "BYDAY="+strings.Join(days, ","))
	}
	for _, list := range []struct {
		name   string
		values []int
	}{{"BYMONTHDAY", r.byMonthDay}, {"BYMONTH", r.byMonth}, {"BYSETPOS", r.bySetPos}} {
		if len(list.values) > 0 {
			texts := []string{}
			for _, value := range list.values {
				texts = append(texts, strconv.Itoa(value))
			}
			parts = append(parts, list.name+"="+strings.Join(texts, ","))
		}
	}
	parts = append(parts, r.other...)
	if r.count > 0 {
		parts = append(parts, "COUNT="+strconv.Itoa(r.count))
	}
	if r.until != "" {
		parts = append(parts, "UNTIL="+r.until)
	}
	if r.fromCompletion {
		parts = append(parts, "from completion")
	}
	return strings.Join(parts, ";")
}

// applyRules attaches the item's repeat, or records why it could not.
// `field` is the source's own name for the repeat, quoted in every loss.
//
// `rules` holds at most the first two rules of the item and `more` counts
// the rest: a task takes one repeat, so two are enough to say there are
// several, and a file may give one item any number.
func (p *parser) applyRules(item *node, field string, rules []rule, more int) {
	if len(rules) == 0 {
		return
	}
	described := []string{}
	for _, entry := range rules {
		described = append(described, entry.describe())
	}
	source := strings.Join(described, " + ")
	if more > 0 {
		source += " + " + strconv.Itoa(more) + " more"
	}
	if len(rules) > 1 {
		if cookie, ok := mergedYearly(rules); ok && more == 0 {
			p.setRecurrence(item, field, source, cookie)
			return
		}
		item.lose(LostRepeatMultiple, field, source, LossDropped, "one repeat is kept per task; this one has several")
		return
	}
	only := rules[0]
	cookie, reason := only.cookie()
	if cookie == "" {
		item.lose(LostRepeatUnsupported, field, source, LossDropped, "no exact equivalent: "+reason)
		return
	}
	if only.until != "" {
		if until, ok := temporal.ParseDate(only.until); ok && until.Before(p.env.Today) {
			item.lose(LostRepeatEnded, field, source, LossDropped, "the repeat ended on "+only.until+", so the task is imported once")
			return
		}
	}
	if !p.setRecurrence(item, field, source, cookie) {
		return
	}
	switch {
	case only.count > 0:
		item.lose(LostRepeatEnd, field+" end", "after "+strconv.Itoa(only.count)+" times", LossDropped,
			"the end of a repeat is not kept; this one keeps repeating until you stop it")
	case only.until != "":
		item.lose(LostRepeatEnd, field+" end", "until "+only.until, LossDropped,
			"the end of a repeat is not kept; this one keeps repeating until you stop it")
	}
}

// anchor is the date a repeat rolls: the deadline when there is one, else the
// start date. That is the store's own precedence.
func (n *node) anchor() *When {
	if n.due != nil {
		return n.due
	}
	return n.start
}

// setRecurrence stores a repeat the engine's own parser accepts unchanged and
// can reach from the item's date. A value that does not round-trip is a loss,
// never a near miss written to the file.
func (p *parser) setRecurrence(item *node, field, source, cookie string) bool {
	parsed := recur.Parse(cookie, "")
	if parsed.Error != "" || !recur.Cookie(parsed.Canonical) || recur.Parse(parsed.Canonical, "").Canonical != parsed.Canonical {
		item.lose(LostRepeatUnsupported, field, source, LossDropped, "this repeat has no exact equivalent")
		return false
	}
	cookie = parsed.Canonical
	if item.completed || item.cancelled {
		item.lose(LostRepeatOnFinished, field, source, LossDropped, "a finished task is imported without its repeat")
		return false
	}
	anchor := item.anchor()
	if anchor == nil {
		item.lose(LostRepeatWithoutDate, field, source, LossDropped, "a repeat needs a date to repeat from, and this task has none")
		return false
	}
	date, _ := temporal.ParseDate(anchor.Date)
	base := cookie
	cookie, _ = steadyCookie(cookie, date)
	next, err := nextDates(cookie, date, p.env.Today, 3)
	if err != nil {
		item.lose(LostRepeatOutOfRange, field, source, LossDropped, "no next date can be reached for it: "+err.Error())
		return false
	}
	item.recur = &recurrence{source: source, cookie: cookie, next: next, fromCompletion: strings.HasPrefix(cookie, ".+")}
	p.reportShortMonths(item, field, source, cookie)
	p.reportAnchor(item, field, base, next)
	return true
}

var (
	monthlyCookie = regexp.MustCompile(`\A\d*m:(.+)\z`)
	leapDayCookie = regexp.MustCompile(`\A\d*y:02-29\z`)
)

// rfcFields are the repeat fields whose source is an iCalendar rule, so what
// the source does in a month without the day is known: it skips it.
var rfcFields = map[string]bool{"RRULE": true, "@repeat-rule": true}

// reportShortMonths says what a repeat on day 29, 30 or 31, or on 29
// February, does where the day does not exist. Tasks moves it to the last
// day of that month. iCalendar skips the month, so for a rule read from one
// the task comes up more often here than it did there. That is a different
// series of dates, so it is a changed value on the item and not only a
// remark. For a format that does not say what it does, the report says what
// Tasks does and that the file leaves the rest open.
func (p *parser) reportShortMonths(item *node, field, source, cookie string) {
	missing, lands := "", "the last day of that month"
	if match := monthlyCookie.FindStringSubmatch(cookie); match != nil {
		day := ""
		for _, spec := range strings.Split(match[1], ",") {
			if number, err := strconv.Atoi(spec); err == nil && number > 28 && spec > day {
				day = spec
			}
		}
		if day != "" {
			missing = "a month that has no day " + day
		}
	} else if leapDayCookie.MatchString(cookie) {
		missing, lands = "a year that has no 29 February", "28 February"
	}
	if missing == "" {
		return
	}
	reason := "in " + missing + " the repeat lands on " + lands + "; the file does not say whether the source skips it instead"
	if rfcFields[field] {
		reason = "iCalendar skips " + missing + "; here the repeat lands on " + lands + " instead, so the task comes up there too"
	}
	item.lose(LostRepeatShortMonth, field, source, LossChanged, reason)
}

// reportAnchor says when Tasks will repeat a task from a different date than
// the source does. Tasks rolls the deadline and moves the start date with
// it; iCalendar, and the formats modelled on it, roll the start date and move
// the deadline with it. For a plain interval of days or weeks the two give
// the same dates and nothing is reported. Where they differ, both dates and
// both series are stated.
//
// `base` is the repeat before it was pinned to the deadline's day of the
// month, and `tasks` is the deadlines Tasks will produce.
func (p *parser) reportAnchor(item *node, field, base string, tasks []string) {
	if item.repeatsFrom == "" || item.start == nil || item.due == nil || strings.HasPrefix(base, ".+") {
		return
	}
	start, startOK := temporal.ParseDate(item.start.Date)
	due, dueOK := temporal.ParseDate(item.due.Date)
	if !startOK || !dueOK || start == due {
		return
	}
	offset := due.Sub(start)
	cookie, _ := steadyCookie(base, start)
	starts, err := nextDates(cookie, start, p.env.Today.AddDays(-offset), len(tasks))
	if err != nil {
		return
	}
	source := make([]string, 0, len(starts))
	for _, text := range starts {
		date, _ := temporal.ParseDate(text)
		source = append(source, date.AddDays(offset).ISO())
	}
	if strings.Join(source, ",") == strings.Join(tasks, ",") {
		return
	}
	item.lose(LostRepeatAnchor, field+" anchor",
		item.repeatsFrom+" "+item.start.Date+" and deadline "+item.due.Date+": deadlines "+strings.Join(source, ", ")+
			" counted from "+item.repeatsFrom+", "+strings.Join(tasks, ", ")+" once imported",
		LossChanged,
		"the source repeats from the start date and the imported task repeats from the deadline, which gives different dates for this rule")
}

var catchUpCookie = regexp.MustCompile(`\A\+\+(\d{1,6})([dwmy])\z`)

// steadyCookie keeps a monthly or yearly repeat on its day. A plain interval
// rolls from the date it last landed on, so "every month" from the 31st
// would land on the 28th in February and then stay on the 28th for good. The
// day-of-month schedule returns to the 31st, which is what the source means.
// It reports the day so the caller can say what happens in a shorter month.
func steadyCookie(cookie string, anchor temporal.Date) (string, string) {
	match := catchUpCookie.FindStringSubmatch(cookie)
	if match == nil {
		return cookie, ""
	}
	interval := ""
	if match[1] != "1" {
		interval = match[1]
	}
	switch {
	case match[2] == "m" && anchor.Day > 28:
		return interval + "m:" + strconv.Itoa(anchor.Day), strconv.Itoa(anchor.Day)
	case match[2] == "y" && anchor.Month == 2 && anchor.Day == 29:
		return interval + "y:02-29", "29"
	}
	return cookie, ""
}

// forward moves a catch-up repeat's anchor along its own grid to the last
// point before today. The engine reaches today by stepping one interval at a
// time, which is right for one completion and far too slow for thousands of
// long-overdue items in one file; from this anchor it takes a single step and
// lands on exactly the same date.
func forward(cookie string, anchor, today temporal.Date) temporal.Date {
	match := catchUpCookie.FindStringSubmatch(cookie)
	if match == nil || !anchor.Before(today) {
		return anchor
	}
	count, _ := strconv.Atoi(match[1])
	unit := match[2]
	if (unit == "m" || unit == "y") && anchor.Day > 28 {
		return anchor
	}
	step := func(steps int) temporal.Date {
		switch unit {
		case "d":
			return anchor.AddDays(steps * count)
		case "w":
			return anchor.AddDays(steps * count * 7)
		case "m":
			return anchor.AddMonths(steps * count)
		default:
			return anchor.AddMonths(steps * count * 12)
		}
	}
	steps := 0
	switch unit {
	case "d", "w":
		days := int(time.Date(today.Year, today.Month, today.Day, 0, 0, 0, 0, time.UTC).Unix()/86400 -
			time.Date(anchor.Year, anchor.Month, anchor.Day, 0, 0, 0, 0, time.UTC).Unix()/86400)
		size := count
		if unit == "w" {
			size *= 7
		}
		steps = (days - 1) / size
	default:
		months := (today.Year-anchor.Year)*12 + int(today.Month) - int(anchor.Month)
		size := count
		if unit == "y" {
			size *= 12
		}
		steps = months/size - 1
	}
	if steps < 0 {
		steps = 0
	}
	for step(steps + 1).Before(today) {
		steps++
	}
	return step(steps)
}

func civil(date temporal.Date) recur.CivilDate {
	return recur.NewCivilDate(int64(date.Year), int(date.Month), date.Day)
}

// nextDates is the dates the engine itself would roll the stored date to,
// which is what a preview shows so a person can check the mapping.
func nextDates(cookie string, anchor, today temporal.Date, count int) ([]string, error) {
	dates, err := recur.Occurrences(cookie, civil(forward(cookie, anchor, today)), civil(today), count)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(dates))
	for _, date := range dates {
		text := date.String()
		if _, ok := temporal.ParseDate(text); !ok {
			return nil, fmt.Errorf("the repeat would roll to %s, outside the years that can be stored", text)
		}
		out = append(out, text)
	}
	return out, nil
}

// firstOccurrence is the first date on or after today a schedule fires on. A
// plain interval has no calendar constraint, so it starts today.
func firstOccurrence(cookie string, today temporal.Date) (temporal.Date, bool) {
	if !recur.Calendar(cookie) {
		return today, true
	}
	yesterday := civil(today.AddDays(-1))
	next, err := recur.NextDate(cookie, yesterday, yesterday)
	if err != nil {
		return temporal.Date{}, false
	}
	return temporal.ParseDate(next.String())
}
