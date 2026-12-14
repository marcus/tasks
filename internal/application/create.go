package application

import (
	"fmt"
	"github.com/marcus/tasks/internal/checklist"
	"strings"

	"github.com/marcus/tasks/internal/links"
	"github.com/marcus/tasks/internal/store"
	"github.com/marcus/tasks/internal/temporal"
)

// PrepareCreateTask applies the creation defaults that belong to the
// application RUNTIME rather than to persistence: the host context, and the two
// link conveniences — configured shorthands in Links expand to their URLs, and a
// title that ends in a URL lifts it into a formal link (links.LiftTitleURL). The
// store receives a complete command and stays unaware of hostnames and
// configuration.
//
// It is exported for the same reason Ruby exports it: the CLI's dry-run path
// must use the SAME preparation a real create uses, so its preview cannot
// disagree with what the store would persist. Preparing a prepared command is a
// no-op, so a caller that previews and then creates the same value gets one
// preparation, not two — which also means a prepared command must be submitted
// as returned: fields changed afterwards are not prepared again.
func (a *Application) PrepareCreateTask(command CreateCommand) CreateCommand {
	prepared := command.clone()
	if prepared.prepared {
		return prepared
	}
	prepared.prepared = true
	prepared.Links = a.expandFormalLinks(prepared.Links)
	prepared.Title, prepared.Links = links.LiftTitleURL(prepared.Title, prepared.Links)
	if !prepared.appliesHostContext() || a.hostContext == "" {
		return prepared
	}
	contexts, ordinary := prepared.partitionTags()
	// The host context comes FIRST and duplicates collapse, so a capture that
	// already names the machine's context does not name it twice.
	effective := []string{a.hostContext}
	for _, context := range contexts {
		if context != a.hostContext {
			effective = append(effective, context)
		}
	}
	prepared.Tags = append(effective, ordinary...)
	return prepared
}

// appliesHostContext is the host-context rule: explicit choices win, and by
// default a PROPOSED create skips it while every other create takes it.
func (c CreateCommand) appliesHostContext() bool {
	switch c.HostContext {
	case HostContextApply:
		return true
	case HostContextSkip:
		return false
	}
	return !strings.EqualFold(strings.TrimSpace(c.State), "PROPOSED")
}

// expandFormalLinks expands every shorthand entry in place of its token. An
// explicit label wins over the token's default one. An entry that is neither a
// URL nor a configured shorthand is passed through untouched: the store's own
// validation refuses it with the message every surface already reports.
func (a *Application) expandFormalLinks(values []links.FormalLink) []links.FormalLink {
	for index, value := range values {
		if links.ValidFormalURL(value.URL) {
			continue
		}
		expanded, ok := a.ExpandFormalLink(value.URL)
		if !ok {
			continue
		}
		if value.Label != "" {
			expanded.Label = value.Label
		}
		values[index] = expanded
	}
	return values
}

// CreateTask creates one live task in one checked store transaction.
func (a *Application) CreateTask(command CreateCommand, operation *OperationContext) Outcome {
	prepared := a.PrepareCreateTask(command)
	dates, messages := createTemporalValues(prepared, a.today(operation))
	if len(messages) > 0 {
		return invalid(messages...)
	}
	if prepared.Body != "" && len(prepared.Notes) > 0 {
		// The store refuses this too, but refusing here as well keeps the
		// message identical whichever half of the port a caller reaches first,
		// and costs nothing: neither spelling has reached the file yet.
		return invalid("body and notes cannot both be supplied")
	}
	notes := prepared.Notes
	if prepared.Body != "" {
		notes = strings.Split(prepared.Body, "\n")
	}
	return Outcome{MutationResult: a.store().CreateTask(store.CreateCommand{
		Title:        prepared.Title,
		Priority:     prepared.Priority,
		Tags:         copyOf(prepared.Tags),
		State:        prepared.State,
		Project:      prepared.Project,
		ParentID:     prepared.ParentID,
		Notes:        copyOf(notes),
		Deferred:     prepared.Deferred,
		Scheduled:    dates.scheduled,
		HasScheduled: dates.hasScheduled,
		Deadline:     dates.deadline,
		HasDeadline:  dates.hasDeadline,
		Recurrence:   prepared.Recurrence,
		RecurAnchor:  prepared.RecurAnchor,
		Lead:         prepared.Lead,
		Links:        append([]links.FormalLink(nil), prepared.Links...),
		Checklist:    append([]checklist.Item(nil), prepared.Checklist...),
		ProposedBy:   prepared.ProposedBy,
	}, a.today(operation))}
}

// createDates is the two dates a create may carry, parsed once.
type createDates struct {
	scheduled    temporal.Value
	hasScheduled bool
	deadline     temporal.Value
	hasDeadline  bool
}

// createTemporalValues is `normalize_create_temporal`: the command carries the
// dates as ISO TEXT because a transport supplies text, and this is the seam that
// turns them into values.
//
// A caller that has already parsed a complete value — an HTTP client's
// `deadline_time: { local, timezone, fold }` — supplies it directly instead, and
// it wins over the text for its own field: the whole point is that the text
// cannot carry a time of day. It is re-validated here rather than trusted,
// because this is the boundary and Ruby's `TemporalValue#initialize` validates
// on construction too; a zone that names no region or a wall time that falls in
// a DST gap must be refused before the transaction, not persisted.
//
// The store owns every RULE about the dates — the recurrence seed, the lead's
// five gates, the dated state default. What is owned here is only "is this a
// date, and is this a resolvable time", because refusing an unparseable one
// before the transaction is the difference between a named argument error and a
// generic invalid.
func createTemporalValues(command CreateCommand, today string) (createDates, []string) {
	dates := createDates{}
	messages := []string{}
	for _, field := range []struct {
		name  string
		text  string
		full  *temporal.Value
		value *temporal.Value
		set   *bool
	}{
		{"scheduled", command.Scheduled, command.ScheduledValue, &dates.scheduled, &dates.hasScheduled},
		{"deadline", command.Deadline, command.DeadlineValue, &dates.deadline, &dates.hasDeadline},
	} {
		if field.full != nil {
			validated, err := temporal.NewValue(
				field.full.Date, field.full.LocalTime, field.full.Timezone, field.full.Fold, true)
			if err != nil {
				messages = append(messages, fmt.Sprintf("%s_time %s", field.name, err))
				continue
			}
			*field.value = validated
			*field.set = true
			continue
		}
		if field.text == "" {
			continue
		}
		date, ok := temporal.ParseDate(field.text)
		if !ok {
			messages = append(messages, fmt.Sprintf("%s must be an ISO date", field.name))
			continue
		}
		*field.value = temporal.Value{Date: date}
		*field.set = true
	}
	_ = today
	return dates, messages
}
