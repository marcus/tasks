package importer

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/marcus/tasks/internal/temporal"
	"github.com/marcus/tasks/internal/timezones"
)

var dateWords = strings.NewReplacer(" AM", "am", " PM", "pm", " am", "am", " pm", "pm", ",", " ")

// earliestYear is the first year a source date is taken at its word. Earlier
// dates in a task export are placeholders or damage, never a real deadline.
const earliestYear = 1900

var (
	fourDigitYear  = regexp.MustCompile(`\d{4}`)
	numericDate    = regexp.MustCompile(`\A(\d{1,2})[-/](\d{1,2})(?:[-/](?:\d{2}|\d{4}))?(?:\s|\z)`)
	dottedDate     = regexp.MustCompile(`\A\d{1,2}\.\d{1,2}(?:\.(?:\d{2}|\d{4}))?`)
	isoDateTime    = regexp.MustCompile(`\A(\d{4})-(\d{2})-(\d{2})(?:[T ](\d{2}):(\d{2})(?::(\d{2}(?:\.\d+)?))?(Z|[+-]\d{2}:?\d{2})?)?\z`)
	collapseSpaces = regexp.MustCompile(`\s+`)
)

// readDate reads a date a person or another app wrote as text. It uses the
// engine's own date grammar, so "15 Jan 2027 9am" means here what it means
// when typed into Tasks. Two readings are flagged rather than trusted: an
// all-numeric date whose day and month could be swapped, and a date with no
// year, which can only be read relative to today.
//
// ok=false means the text is not a date the engine understands; the caller
// reports it as a loss with the original text.
func (p *parser) readDate(item *node, field, text string) (*When, bool) {
	cleaned := strings.TrimSpace(collapseSpaces.ReplaceAllString(text, " "))
	if cleaned == "" {
		return nil, false
	}
	if when, ok := p.readISO(item, field, cleaned); ok {
		return when, true
	}
	// The engine writes a.m./p.m. as "am"/"pm" and separates numeric dates
	// with "-" or "/".
	normal := dateWords.Replace(cleaned)
	normal = strings.TrimSpace(collapseSpaces.ReplaceAllString(normal, " "))
	if match := dottedDate.FindString(normal); match != "" {
		normal = strings.ReplaceAll(match, ".", "/") + normal[len(match):]
	}
	value, err := temporal.ParseExpression(normal, temporal.ParseOptions{Today: p.env.Today, Order: p.order})
	if err != nil {
		return nil, false
	}
	when := &When{Date: value.Date.ISO(), Time: value.LocalTime}
	if match := numericDate.FindStringSubmatch(normal); match != nil {
		first, _ := strconv.Atoi(match[1])
		second, _ := strconv.Atoi(match[2])
		if first <= 12 && second <= 12 && first != second {
			order := "month first"
			if p.order == temporal.DMY {
				order = "day first"
			}
			item.warn(WarnAmbiguousDate, field, text,
				"\""+quoted(text)+"\" was read "+order+" as "+when.Date+"; set the date order if the day and month are swapped")
		}
	}
	if !fourDigitYear.MatchString(normal) {
		item.warn(WarnRelativeDate, field, text,
			"\""+quoted(text)+"\" names no year and was read relative to today as "+when.Date)
	}
	return when, true
}

// readISO reads the unambiguous machine spellings: a date, a date and wall
// time, and a wall time with a UTC designator. A numeric offset other than
// UTC is not a zone, so that instant is kept by converting it to UTC, with a
// loss that says so.
func (p *parser) readISO(item *node, field, text string) (*When, bool) {
	match := isoDateTime.FindStringSubmatch(text)
	if match == nil {
		return nil, false
	}
	date, ok := temporal.ParseDate(match[1] + "-" + match[2] + "-" + match[3])
	if !ok {
		return nil, false
	}
	when := &When{Date: date.ISO()}
	if match[4] == "" {
		return when, true
	}
	when.Time = match[4] + ":" + match[5]
	if !temporal.ValidLocal(when.Time) {
		return nil, false
	}
	if len(match[6]) >= 2 && match[6][:2] > "60" {
		return nil, false
	}
	if strings.Trim(match[6], "0.") != "" {
		dropSeconds(item, field, text)
	}
	switch offset := match[7]; {
	case offset == "":
	case offset == "Z" || strings.Trim(offset, "+-:0") == "":
		when.Timezone = "UTC"
	default:
		instant, err := time.Parse("2006-01-02T15:04Z07:00", when.Date+"T"+when.Time+normalOffset(offset))
		if err != nil {
			return nil, false
		}
		utc := instant.UTC()
		when = &When{Date: temporal.DateOf(utc).ISO(), Time: utc.Format("15:04"), Timezone: "UTC"}
		item.lose(LostUTCOffset, field, text, LossChanged,
			"a UTC offset is not a time zone; the same instant is stored in UTC")
	}
	return when, true
}

// dropSeconds reports a time stored without its seconds: Tasks keeps times to
// the minute.
func dropSeconds(item *node, field, original string) {
	item.lose(LostSeconds, field, original, LossChanged, "times are kept to the minute; the seconds are not kept")
}

func normalOffset(offset string) string {
	if strings.Contains(offset, ":") {
		return offset
	}
	return offset[:3] + ":" + offset[3:]
}

// zone attaches a source time zone to a timed value. A zone the engine does
// not know leaves the time floating and says so: a wrong zone would move the
// task to another instant, a floating time keeps the clock reading.
func (p *parser) zone(item *node, field string, when *When, zone string) {
	zone = strings.TrimSpace(zone)
	if when == nil || when.Time == "" || zone == "" || when.Timezone != "" {
		return
	}
	id, err := timezones.Get(zone)
	if err != nil {
		item.warn(WarnUnknownTimezone, field, zone,
			"time zone \""+quoted(zone)+"\" is not a known zone; "+when.Time+" is kept as a floating time")
		return
	}
	when.Timezone = id
}

// settle validates a date the way the store will and drops only the part that
// cannot be stored. A wall time that does not exist in its zone (a daylight
// saving gap) keeps the date and loses the time, with the original quoted.
func (p *parser) settle(item *node, field, original string, when *When) *When {
	if when == nil {
		return nil
	}
	date, ok := temporal.ParseDate(when.Date)
	if !ok {
		item.lose(LostDateOutOfRange, field, original, LossDropped, "it is not a date that can be stored")
		return nil
	}
	if date.Year < earliestYear {
		item.lose(LostDateOutOfRange, field, original, LossDropped, "a date before "+strconv.Itoa(earliestYear)+" is not a task date; the task is imported without it")
		return nil
	}
	if when.Time == "" {
		when.Timezone = ""
		return when
	}
	if _, err := temporal.NewValue(date, when.Time, when.Timezone, 0, true); err != nil {
		item.lose(LostTimeUnreadable, field, original, LossChanged, "the time "+when.Time+" cannot be stored ("+err.Error()+"); the date is kept without it")
		return &When{Date: when.Date}
	}
	return when
}

// closeOn records the day a finished item was closed, when Tasks can store
// that day. A completion date before 1900, or one that is not a calendar date
// at all (a year-zero instant can land on day -001-12-31 in the reader's
// zone), is reported with the original value and the item is closed as of
// today instead: a closed day the store's checker refuses would make the
// apply fail after the preview said it would succeed.
func (p *parser) closeOn(item *node, field, original, day string) {
	date, ok := temporal.ParseDate(day)
	if ok && date.Year >= earliestYear {
		item.closedOn = date.ISO()
		return
	}
	item.closedOn, item.closedLost = "", true
	item.lose(LostCompletionDate, field, original, LossChanged,
		"it is not a completion date that can be stored; the task is closed as of today")
}

// instantDate is the calendar day of a UTC instant where the reader is, used
// for completion timestamps, which Tasks stores as a day.
func (p *parser) instantDate(instant time.Time) string {
	location, err := timezones.Load(p.env.Timezone)
	if err != nil {
		location = time.UTC
	}
	return temporal.DateOf(instant.In(location)).ISO()
}
