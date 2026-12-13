// Package importer turns the bytes of a task file from another app into a
// proposal a person can check before anything is written.
//
// It is pure. Callers pass the source bytes and the library's records; the
// package opens no file and no socket, so the same code runs behind the CLI,
// the HTTP and stdio API, the embedded engine and the WASI build. The store
// owns the lock, the revision and the single journal step; this package owns
// what the file means.
//
// The work is two steps. Parse reads one of the supported formats into
// neutral nodes and records, per item, every field Tasks cannot hold. Plan
// places those nodes against the library: destination, states, source
// identifiers, duplicates and the counts a person reads. Build then turns a
// plan and a selection into the records one write installs.
//
// Nothing here guesses silently. A value read under an assumption carries a
// warning that names the assumption, a value Tasks cannot hold is a loss that
// quotes the original, and a limit is a refusal rather than a truncation.
package importer

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/marcus/tasks/internal/links"
	"github.com/marcus/tasks/internal/temporal"
)

// The formats, by the name a caller declares and a proposal reports.
const (
	FormatTodoist = "todoist"
	FormatJSON    = "json"
	FormatICS     = "ics"
	FormatCSV     = "csv"
	FormatText    = "text"
)

// Formats is every declared format name, in documentation order.
var Formats = []string{FormatTodoist, FormatJSON, FormatICS, FormatCSV, FormatText}

// InterchangeVersion is the `format` member of the JSON interchange document.
const InterchangeVersion = "tasks-import/1"

// The limits. Each is a refusal: a file over one is never partly imported.
const (
	// MaxSourceBytes is the largest source file accepted.
	MaxSourceBytes = 8 << 20
	// MaxItems is the largest number of tasks and projects in one file.
	MaxItems = 10000
	// tokenVersion changes whenever a mapping rule changes, so a proposal
	// made by one build is never applied by another that reads the file
	// differently.
	tokenVersion = "i1"
)

// Refusal codes. Adapters map them onto exit codes and HTTP statuses.
const (
	RefusalTooLarge           = "too_large"
	RefusalTooManyItems       = "too_many_items"
	RefusalTooDeep            = "too_deep"
	RefusalMalformed          = "malformed_source"
	RefusalUnsupportedFormat  = "unsupported_format"
	RefusalInvalidOptions     = "invalid_options"
	RefusalUnknownDestination = "unknown_destination"
)

// Refusal is an import that cannot be previewed or applied at all. Line is
// the 1-based source line when the problem has one.
type Refusal struct {
	Code    string `json:"reason"`
	Message string `json:"message"`
	Line    int    `json:"line,omitempty"`
}

func (r *Refusal) Error() string { return r.Message }

func refuse(code, format string, args ...any) *Refusal {
	return &Refusal{Code: code, Message: fmt.Sprintf(format, args...)}
}

func tooManyItems() *Refusal {
	return refuse(RefusalTooManyItems,
		"the file has more than %d tasks and projects, the largest import. Split it and import the parts.", MaxItems)
}

func refuseAt(line int, code, format string, args ...any) *Refusal {
	return &Refusal{Code: code, Message: fmt.Sprintf(format, args...), Line: line}
}

// Options are the caller's choices. They are part of the token, so a
// proposal is bound to exactly the options that produced it.
type Options struct {
	// Format is a declared format name, or "" to detect it.
	Format string
	// Into is the id of the section everything is filed under. Empty means
	// the default: tasks into Inbox, source lists into Projects.
	Into string
	// Columns maps an import field to a header of a generic CSV file. A
	// field left out is matched by its usual header names.
	Columns map[string]string
	// DateOrder reads an all-numeric date: "mdy" (the default) or "dmy".
	DateOrder string
}

// Environment is what the caller knows about the reader and the library's
// rules. It is part of the token as well: a proposal names dates relative to
// today, so it does not survive midnight.
type Environment struct {
	Today    temporal.Date
	Timezone string
	MaxDepth int
}

// When is one date as the proposal shows it and the record stores it.
type When struct {
	Date     string `json:"date"`
	Time     string `json:"time,omitempty"`
	Timezone string `json:"timezone,omitempty"`
}

// Loss is one source field Tasks cannot hold, or holds differently. Kind is
// "dropped" when the value is not imported and "changed" when it is imported
// in another shape. Value is the original, as the source spelled it.
type Loss struct {
	Field  string `json:"field"`
	Value  string `json:"value"`
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
}

// The two loss kinds.
const (
	LossDropped = "dropped"
	LossChanged = "changed"
)

// Warning is a value that was read under an assumption a person should check.
type Warning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Field   string `json:"field,omitempty"`
	Value   string `json:"value,omitempty"`
	Line    int    `json:"line,omitempty"`
}

// Warning codes.
const (
	WarnAmbiguousDate     = "ambiguous_date"
	WarnRelativeDate      = "relative_date"
	WarnUnknownColumn     = "unknown_column"
	WarnRecurrenceStart   = "recurrence_start_assumed"
	WarnRecurrenceClamp   = "recurrence_month_end"
	WarnUnknownTimezone   = "unknown_timezone"
	WarnCompletionDate    = "completion_date_unknown"
	WarnUntitled          = "untitled"
	WarnStructure         = "structure"
	WarnSkippedComponents = "skipped_components"
	WarnPriorityScale     = "priority_scale_assumed"
	WarnUnreadableValue   = "unreadable_value"
)

// MappingNote states one rule the format's fields were read by, so the
// mapping is something a person can read rather than infer.
type MappingNote struct {
	Source string `json:"source"`
	Target string `json:"target"`
	Rule   string `json:"rule"`
}

// ColumnMapping is one header of a generic CSV file and the field it feeds.
// A nil Field is a column that is not imported.
type ColumnMapping struct {
	Column string  `json:"column"`
	Field  *string `json:"field"`
}

// recurrence is a repeat as the source wrote it and as the engine stores it.
type recurrence struct {
	source string
	cookie string
	// next is the dates the engine rolls the stored date to, worked out once.
	next []string
}

// node is one task or project in the neutral tree every format parses into.
type node struct {
	project   bool
	nativeID  string
	title     string
	notes     []string
	completed bool
	cancelled bool
	closedOn  string
	priority  string
	tags      []string
	start     *When
	due       *When
	recur     *recurrence
	links     []links.FormalLink
	children  []*node
	losses    []Loss
	warnings  []Warning
	line      int
}

func (n *node) lose(field, value, kind, reason string) {
	n.losses = append(n.losses, Loss{Field: field, Value: value, Kind: kind, Reason: reason})
}

func (n *node) warn(code, field, value, message string) {
	n.warnings = append(n.warnings, Warning{Code: code, Field: field, Value: value, Message: message, Line: n.line})
}

// document is one parsed file.
type document struct {
	format   string
	roots    []*node
	warnings []Warning
	losses   []Loss
	mapping  []MappingNote
	columns  []ColumnMapping
}

func (d *document) warn(code, field, value, message string, line int) {
	d.warnings = append(d.warnings, Warning{Code: code, Field: field, Value: value, Message: message, Line: line})
}

// parser is the context one format adapter reads in.
type parser struct {
	options Options
	env     Environment
	order   temporal.Order
}

// parse reads the source in its declared or detected format. Detection is by
// structure only and never falls back to "plain text": a file that matches
// nothing is refused so a spreadsheet is not imported as one task per row of
// commas.
func parse(source []byte, options Options, env Environment) (*document, bool, *Refusal) {
	if len(source) > MaxSourceBytes {
		return nil, false, refuse(RefusalTooLarge,
			"the file is %d bytes; the largest import is %d bytes (8 MiB). Split it and import the parts.",
			len(source), MaxSourceBytes)
	}
	if !utf8.Valid(source) {
		return nil, false, refuse(RefusalMalformed, "the file is not valid UTF-8. Export or save it as UTF-8 and try again.")
	}
	source = bytes.TrimPrefix(source, []byte("\xef\xbb\xbf"))
	switch options.DateOrder {
	case "", "mdy", "dmy":
	default:
		return nil, false, refuse(RefusalInvalidOptions, "date_order must be mdy or dmy")
	}
	format, detected := options.Format, false
	if format == "" {
		format = detect(source)
		detected = true
		if format == "" {
			return nil, false, refuse(RefusalUnsupportedFormat,
				"could not tell which format this file is in. Declare one of: %s.", strings.Join(Formats, ", "))
		}
	}
	if len(options.Columns) > 0 && format != FormatCSV {
		return nil, false, refuse(RefusalInvalidOptions, "a column mapping applies only to the csv format")
	}
	p := &parser{options: options, env: env, order: temporal.OrderNamed(options.DateOrder)}
	var doc *document
	var refusal *Refusal
	switch format {
	case FormatTodoist:
		doc, refusal = p.parseTodoist(source)
	case FormatJSON:
		doc, refusal = p.parseInterchange(source)
	case FormatICS:
		doc, refusal = p.parseICS(source)
	case FormatCSV:
		doc, refusal = p.parseCSV(source)
	case FormatText:
		doc, refusal = p.parseText(source)
	default:
		return nil, false, refuse(RefusalUnsupportedFormat,
			"unknown format %q. Supported formats: %s.", format, strings.Join(Formats, ", "))
	}
	if refusal != nil {
		return nil, false, refusal
	}
	doc.format = format
	count := 0
	var walk func(nodes []*node) *Refusal
	walk = func(nodes []*node) *Refusal {
		for _, item := range nodes {
			count++
			if count > MaxItems {
				return tooManyItems()
			}
			if refusal := walk(item.children); refusal != nil {
				return refusal
			}
		}
		return nil
	}
	if refusal := walk(doc.roots); refusal != nil {
		return nil, false, refusal
	}
	if count == 0 {
		return nil, false, refuse(RefusalMalformed, "the file contains no tasks")
	}
	return doc, detected, nil
}

// detect names a format from the file's structure, or "" when none fits.
func detect(source []byte) string {
	trimmed := bytes.TrimSpace(source)
	if len(trimmed) == 0 {
		return ""
	}
	if trimmed[0] == '{' {
		return FormatJSON
	}
	upper := bytes.ToUpper(trimmed)
	if bytes.HasPrefix(upper, []byte("BEGIN:VCALENDAR")) || bytes.HasPrefix(upper, []byte("BEGIN:VTODO")) {
		return FormatICS
	}
	first := trimmed
	if index := bytes.IndexByte(trimmed, '\n'); index >= 0 {
		first = trimmed[:index]
	}
	// A Todoist export names its columns exactly; a header that merely
	// contains those words is some other CSV.
	if delimiter := csvDelimiter(string(first)); delimiter != 0 {
		headers := splitHeader(string(first), delimiter)
		names := map[string]bool{}
		for _, header := range headers {
			names[strings.ToUpper(strings.TrimSpace(header))] = true
		}
		if delimiter == ',' && names["TYPE"] && names["CONTENT"] {
			return FormatTodoist
		}
		// CSV is tried before text: a cell may hold lines that look like a
		// checklist, and a checklist never opens with a header row that
		// names a title column.
		if _, found := suggestColumn(headers, "title"); found {
			return FormatCSV
		}
	}
	if textStructured(trimmed) {
		return FormatText
	}
	return ""
}

// Token binds a proposal to the exact source bytes, the options, the reader's
// day and zone, the nesting limit and the library revision. Every part is
// length-prefixed so no two inputs can be re-split into the same digest.
func Token(source []byte, options Options, env Environment, revision string) string {
	columns := make([]string, 0, len(options.Columns))
	for field, column := range options.Columns {
		columns = append(columns, field+"="+column)
	}
	sort.Strings(columns)
	settings, _ := json.Marshal([]any{
		tokenVersion, options.Format, options.Into, columns, options.DateOrder,
		env.Today.ISO(), env.Timezone, env.MaxDepth, revision,
	})
	digest := sha256.New()
	for _, part := range [][]byte{settings, source} {
		var header [8]byte
		size := uint64(len(part))
		for index := 0; index < 8; index++ {
			header[index] = byte(size >> (8 * (7 - index)))
		}
		digest.Write(header[:])
		digest.Write(part)
	}
	return tokenVersion + "." + hex.EncodeToString(digest.Sum(nil))
}

// FormatLabel is the name a person reads for a format.
func FormatLabel(format string) string {
	switch format {
	case FormatTodoist:
		return "Todoist CSV"
	case FormatJSON:
		return "Tasks interchange JSON"
	case FormatICS:
		return "iCalendar"
	case FormatCSV:
		return "CSV"
	case FormatText:
		return "text checklist"
	}
	return format
}
