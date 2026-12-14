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
	"github.com/marcus/tasks/internal/checklist"
	"sort"
	"strconv"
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
	// MaxReports is the largest number of losses and warnings one proposal
	// carries. A real export stays far below it; a file that passes it is
	// not a task list, and reading on would cost memory without limit.
	MaxReports = 100000
	// MaxColumns is the widest row a delimited file may have.
	MaxColumns = 1000
	// MaxRowBytes is the longest row a delimited file may have.
	MaxRowBytes = 1 << 20
	// MaxQuotedBytes is the most of an original value a loss or a warning
	// quotes. A longer one is cut there and its full length stated.
	MaxQuotedBytes = 240
	// MaxTags is the most tags one imported task keeps. More are reported.
	MaxTags = 50
	// tokenVersion changes whenever a mapping rule changes, so a proposal
	// made by one build is never applied by another that reads the file
	// differently.
	tokenVersion = "i3"
)

// Refusal codes. Adapters map them onto exit codes and HTTP statuses.
const (
	RefusalTooLarge           = "too_large"
	RefusalTooManyItems       = "too_many_items"
	RefusalTooManyReports     = "too_many_losses"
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

func tooManyReports() *Refusal {
	return refuse(RefusalTooManyReports,
		"the file has more than %d values that cannot be kept or had to be assumed, so it does not look like a task list. Check the format, or split the file and import the parts.", MaxReports)
}

func tooDeep(item *node, depth, limit int) *Refusal {
	return refuseAt(item.line, RefusalTooDeep,
		"\"%s\" is nested %d tasks deep and this library allows %d (max_depth). Raise the limit or flatten the file; nothing was imported.",
		quoted(item.title), depth, limit)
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

// Loss is one source field that is not imported, or is imported differently.
// Kind is "dropped" when the value is not imported and "changed" when it is
// imported in another shape. Value is the original, as the source spelled it.
//
// Code names the reason and does not change; Reason says it in a sentence.
// The sentence is about the file and what the import does with it. It names
// no application and promises nothing about the one that shows it, so a host
// can print it as it is or say the code in its own words.
type Loss struct {
	Code   string `json:"code"`
	Field  string `json:"field"`
	Value  string `json:"value"`
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
	// Line is the 1-based source line of a loss that belongs to no item.
	Line int `json:"line,omitempty"`
}

// The two loss kinds.
const (
	LossDropped = "dropped"
	LossChanged = "changed"
)

// Loss codes. Each names why a value was not imported or was imported in
// another shape, in a form that does not change when the sentence does, so a
// client can say it in its own words. docs/import-format.md lists them.
const (
	LostAlarm               = "alarm"
	LostAssignee            = "assignee"
	LostAuthor              = "author"
	LostAutoComplete        = "auto_complete"
	LostChecklist           = "checklist"
	LostComment             = "comment"
	LostCompletionDate      = "completion_date"
	LostContainerLine       = "container_line"
	LostControlCharacters   = "control_characters"
	LostCreatedDate         = "created_date"
	LostDateLanguage        = "date_language"
	LostDateOutOfRange      = "date_out_of_range"
	LostDateUnreadable      = "date_unreadable"
	LostDuration            = "duration"
	LostFlag                = "flag"
	LostHiddenCharacters    = "hidden_characters"
	LostKept                = "kept_on_task"
	LostLinkAsText          = "link_as_text"
	LostLocation            = "location"
	LostLooseText           = "loose_text"
	LostModifiedDate        = "modified_date"
	LostOrphanComment       = "orphan_comment"
	LostPlannedDate         = "planned_date"
	LostPriority            = "priority_unreadable"
	LostProjectField        = "project_field"
	LostRelation            = "relation"
	LostRepeatAnchor        = "repeat_anchor"
	LostRepeatEnd           = "repeat_end"
	LostRepeatEnded         = "repeat_ended"
	LostRepeatMultiple      = "repeat_multiple"
	LostRepeatOnFinished    = "repeat_on_finished"
	LostRepeatOutOfRange    = "repeat_out_of_range"
	LostRepeatShortMonth    = "repeat_short_month"
	LostRepeatUnreadable    = "repeat_unreadable"
	LostRepeatUnsupported   = "repeat_unsupported"
	LostRepeatWithoutDate   = "repeat_without_date"
	LostRepeatWithoutRule   = "repeat_without_rule"
	LostRepeatedProperty    = "repeated_property"
	LostReservedTag         = "reserved_tag"
	LostSeconds             = "seconds"
	LostSequential          = "sequential"
	LostStatus              = "status"
	LostStatusUnknown       = "status_unknown"
	LostTagChanged          = "tag_changed"
	LostTimeUnreadable      = "time_unreadable"
	LostTooManyLinks        = "too_many_links"
	LostTooManyTags         = "too_many_tags"
	LostUTCOffset           = "utc_offset"
	LostUnknownRow          = "unknown_row"
	LostUnmappedColumn      = "unmapped_column"
	LostUnsupportedProperty = "unsupported_property"
	LostViewSetting         = "view_setting"
)

// LossCodes is every loss code, in documentation order.
var LossCodes = []string{LostAlarm, LostAssignee, LostAuthor, LostAutoComplete, LostChecklist, LostComment, LostCompletionDate, LostContainerLine, LostControlCharacters, LostCreatedDate, LostDateLanguage, LostDateOutOfRange, LostDateUnreadable, LostDuration, LostFlag, LostHiddenCharacters, LostKept, LostLinkAsText, LostLocation, LostLooseText, LostModifiedDate, LostOrphanComment, LostPlannedDate, LostPriority, LostProjectField, LostRelation, LostRepeatAnchor, LostRepeatEnd, LostRepeatEnded, LostRepeatMultiple, LostRepeatOnFinished, LostRepeatOutOfRange, LostRepeatShortMonth, LostRepeatUnreadable, LostRepeatUnsupported, LostRepeatWithoutDate, LostRepeatWithoutRule, LostRepeatedProperty, LostReservedTag, LostSeconds, LostSequential, LostStatus, LostStatusUnknown, LostTagChanged, LostTimeUnreadable, LostTooManyLinks, LostTooManyTags, LostUTCOffset, LostUnknownRow, LostUnmappedColumn, LostUnsupportedProperty, LostViewSetting}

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
	WarnTimezoneAssumed   = "timezone_assumed"
	WarnUnknownTimezone   = "unknown_timezone"
	WarnCompletionDate    = "completion_date_unknown"
	WarnUntitled          = "untitled"
	WarnEmptyItemSkipped  = "empty_item_skipped"
	WarnStructure         = "structure"
	WarnSkippedComponents = "skipped_components"
	WarnPriorityScale     = "priority_scale_assumed"
	WarnUnreadableValue   = "unreadable_value"
)

// WarningCodes is every warning code, in documentation order.
var WarningCodes = []string{WarnAmbiguousDate, WarnRelativeDate, WarnUnknownColumn, WarnRecurrenceStart, WarnTimezoneAssumed,
	WarnUnknownTimezone, WarnCompletionDate, WarnUntitled, WarnEmptyItemSkipped, WarnStructure, WarnSkippedComponents, WarnPriorityScale, WarnUnreadableValue}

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
	anchor string
	// next is the dates the engine rolls the stored date to, worked out once.
	next []string
	// fromCompletion marks a repeat counted from the day the task is done,
	// whose next dates are therefore only a projection.
	fromCompletion bool
}

// node is one task or project in the neutral tree every format parses into.
type node struct {
	project   bool
	nativeID  string
	title     string
	notes     []string
	completed bool
	cancelled bool
	// someday holds an open task indefinitely: the On Hold marker.
	someday bool
	// unfiled files a top-level task at the library root instead of Inbox.
	unfiled bool
	// area is a top-level section: an area of responsibility.
	area bool
	// explicitProject is an interchange item of kind "project": a project by
	// the source's own word, which marks it (role) wherever it may be one.
	explicitProject bool
	// heading is a project heading: a section only directly inside a project.
	heading  bool
	closedOn string
	// closedLost is set when the source gave a completion date Tasks cannot
	// store; that loss already says the task is closed as of today.
	closedLost bool
	priority   string
	tags       []string
	start      *When
	due        *When
	recur      *recurrence
	// repeatsFrom is the source's name for its start date when the source
	// counts a repeat from that date rather than from the deadline.
	repeatsFrom string
	links       []links.FormalLink
	checklist   []checklist.Item
	children    []*node
	losses      []Loss
	warnings    []Warning
	line        int
	// depth is how many tasks deep the item sits, itself included; a project
	// does not count. It is set as the item is placed under its parent.
	depth int
	// counts is the parse this node belongs to; nil for a scratch node.
	counts *budget
}

func (n *node) lose(code, field, value, kind, reason string) {
	if n.counts.report() {
		n.losses = append(n.losses, Loss{Code: code, Field: quoted(field), Value: quoted(value), Kind: kind, Reason: reason})
	}
}

func (n *node) warn(code, field, value, message string) {
	if n.counts.report() {
		n.warnings = append(n.warnings, Warning{Code: code, Field: quoted(field), Value: quoted(value), Message: message, Line: n.line})
	}
}

// quoted is an original value as a report carries it. A report exists to be
// read, and a value may be as long as the file (an attachment written into
// an iCalendar property, a document pasted into a cell). Past MaxQuotedBytes
// the value is cut at a character boundary and its full length is stated, so
// what is shown is never mistaken for all of it.
func quoted(value string) string {
	if len(value) <= MaxQuotedBytes {
		return value
	}
	cut := MaxQuotedBytes
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut] + "… (" + strconv.Itoa(len(value)) + " bytes in all)"
}

// budget counts what one parse has produced so far. Every adapter makes its
// items and its reports through it, so a limit is refused the moment it is
// passed, while the file is still being read, and never after the whole of an
// oversized file has been turned into nodes. Once a limit is passed nothing
// more is kept: the adapter's loop sees the refusal and stops.
type budget struct {
	items   int
	reports int
	refusal *Refusal
}

// item counts one task or project and reports whether it is within the limit.
func (b *budget) item() bool {
	if b == nil {
		return true
	}
	b.items++
	if b.items > MaxItems && b.refusal == nil {
		b.refusal = tooManyItems()
	}
	return b.refusal == nil
}

// report counts one loss or warning and reports whether it may be kept.
func (b *budget) report() bool {
	if b == nil {
		return true
	}
	b.reports++
	if b.reports > MaxReports && b.refusal == nil {
		b.refusal = tooManyReports()
	}
	return b.refusal == nil
}

// document is one parsed file.
type document struct {
	format   string
	roots    []*node
	warnings []Warning
	losses   []Loss
	mapping  []MappingNote
	columns  []ColumnMapping
	counts   *budget
	// empty is how many items were left out because they had nothing in
	// them.
	empty int
}

func (d *document) warn(code, field, value, message string, line int) {
	if d.counts.report() {
		d.warnings = append(d.warnings, Warning{Code: code, Field: quoted(field), Value: quoted(value), Message: message, Line: line})
	}
}

// lose records something in the file that belongs to no item.
func (d *document) lose(code, field, value, kind, reason string, line int) {
	if d.counts.report() {
		d.losses = append(d.losses, Loss{Code: code, Field: quoted(field), Value: quoted(value), Kind: kind, Reason: reason, Line: line})
	}
}

// parser is the context one format adapter reads in.
type parser struct {
	options Options
	env     Environment
	order   temporal.Order
	counts  *budget
	// assumedZones is every zone a time was pinned to on an assumption, in
	// the order first seen.
	assumedZones []string
	// empty is how many items of an interchange document were left out for
	// having nothing in them, and emptyPaths names the first of them.
	empty      int
	emptyPaths []string
}

// document starts the parsed file an adapter fills in.
func (p *parser) document(mapping ...MappingNote) *document {
	return &document{mapping: mapping, counts: p.counts}
}

// node makes one task or project and counts it against the item limit.
func (p *parser) node(line int) *node {
	p.counts.item()
	return &node{line: line, counts: p.counts}
}

// over is the limit this parse has passed, if any. Every adapter checks it
// once per row, line or item it reads.
func (p *parser) over() *Refusal { return p.counts.refusal }

// place files a child under its parent, or at the top level when parent is
// nil, and refuses nesting deeper than the library allows as soon as it is
// seen. The parent must already be placed.
func (p *parser) place(doc *document, parent, child *node) {
	depth := 0
	if parent != nil {
		depth = parent.depth
		parent.children = append(parent.children, child)
	} else {
		doc.roots = append(doc.roots, child)
	}
	p.deepen(child, depth)
}

// deepen sets the depth of an item and of everything already under it.
func (p *parser) deepen(item *node, parentDepth int) {
	item.depth = parentDepth
	if !item.project {
		item.depth++
		if item.depth > 1 && item.depth > p.env.MaxDepth && p.counts.refusal == nil {
			p.counts.refusal = tooDeep(item, item.depth, p.env.MaxDepth)
		}
	}
	for _, child := range item.children {
		p.deepen(child, item.depth)
	}
}

// Source is one file read and understood, before it is placed against a
// library. Reading needs no library and no lock, so a caller reads first and
// holds the library only for the planning and the write.
type Source struct {
	doc      *document
	detected bool
	options  Options
	env      Environment
	digest   [sha256.Size]byte
}

// Read parses the source in its declared or detected format. Detection is by
// structure only and never falls back to "plain text": a file that matches
// nothing is refused so a spreadsheet is not imported as one task per row of
// commas.
//
// The limits are applied as the file is read. The size is checked before
// anything else; items, losses, warnings and nesting are counted by the
// adapter as it goes, and the first one passed ends the read.
func Read(source []byte, options Options, env Environment) (*Source, *Refusal) {
	if len(source) > MaxSourceBytes {
		return nil, refuse(RefusalTooLarge,
			"the file is %d bytes; the largest import is %d bytes (8 MiB). Split it and import the parts.",
			len(source), MaxSourceBytes)
	}
	read := &Source{options: options, env: env, digest: sha256.Sum256(source)}
	if !utf8.Valid(source) {
		// The commonest case has a name: spreadsheets and some exports
		// write UTF-16, which begins with a byte order mark.
		if len(source) >= 2 && ((source[0] == 0xff && source[1] == 0xfe) || (source[0] == 0xfe && source[1] == 0xff)) {
			return nil, refuse(RefusalMalformed, "the file is UTF-16 text and an import reads UTF-8. Convert it to UTF-8, or export or save it as UTF-8, and try again.")
		}
		return nil, refuse(RefusalMalformed, "the file is not valid UTF-8. Export or save it as UTF-8 and try again.")
	}
	source = bytes.TrimPrefix(source, []byte("\xef\xbb\xbf"))
	switch options.DateOrder {
	case "", "mdy", "dmy":
	default:
		return nil, refuse(RefusalInvalidOptions, "date_order must be mdy or dmy")
	}
	format := options.Format
	if format == "" {
		var unreadable *Refusal
		format, unreadable = detect(source)
		read.detected = true
		if unreadable != nil {
			return nil, unreadable
		}
		if format == "" {
			return nil, refuse(RefusalUnsupportedFormat,
				"could not tell which format this file is in. Declare one of: %s.", strings.Join(Formats, ", "))
		}
	}
	if len(options.Columns) > 0 && format != FormatCSV {
		return nil, refuse(RefusalInvalidOptions, "a column mapping applies only to the csv format")
	}
	p := &parser{options: options, env: env, order: temporal.OrderNamed(options.DateOrder), counts: &budget{}}
	var doc *document
	var refusal *Refusal
	switch format {
	case FormatTodoist:
		doc, refusal = p.parseTodoist(source)
	case FormatJSON:
		doc, refusal = p.parseInterchange(source)
	case FormatICS:
		doc, refusal = p.parseICS(string(source))
	case FormatCSV:
		doc, refusal = p.parseCSV(source)
	case FormatText:
		doc, refusal = p.parseText(string(source))
	default:
		return nil, refuse(RefusalUnsupportedFormat,
			"unknown format %q. Supported formats: %s.", format, strings.Join(Formats, ", "))
	}
	if refusal == nil {
		ownFirstLines(doc.roots)
		refusal = p.over()
	}
	if refusal != nil {
		return nil, refusal
	}
	if p.counts.items == 0 || len(doc.roots) == 0 {
		if doc != nil && doc.empty > 0 {
			return nil, refuse(RefusalMalformed, "the file contains no tasks: every item in it is empty")
		}
		return nil, refuse(RefusalMalformed, "the file contains no tasks")
	}
	doc.format = format
	read.doc = doc
	return read, nil
}

// ownFirstLines keeps a file from writing the one line of notes that means
// something to a later import. A project that is brought along as a
// container is marked by the first line of its notes, and a project's notes
// are the file's own text; a file whose notes open with that very line would
// make a project that a later import takes for a container and fills in. The
// line keeps its words and loses its full stop, which is reported, so it
// reads the same to a person and is no longer the marker. A task needs no
// such care: the first line of its notes is always the import's own.
func ownFirstLines(nodes []*node) {
	for _, item := range nodes {
		if item.project && len(item.notes) > 0 {
			first, rest, more := strings.Cut(item.notes[0], "\n")
			if containerMarker.MatchString(first) {
				item.lose(LostContainerLine, "notes", first, LossChanged,
					"the line is the one an import writes on a project it brought along as a container; its full stop was removed so a later import does not take this project for one")
				item.notes[0] = strings.TrimSuffix(first, ".")
				if more {
					item.notes[0] += "\n" + rest
				}
			}
		}
		ownFirstLines(item.children)
	}
}

// Format is the format the source was read as.
func (s *Source) Format() string { return s.doc.format }

// Token is the token of the proposal this source makes against a library at
// the given revision.
func (s *Source) Token(revision string) string {
	return tokenFor(s.digest, s.options, s.env, revision)
}

// detect names a format from the file's structure, or "" when none fits. A
// file that opens with a delimited row too wide or too long to be a header,
// and is nothing else either, is refused for that: "could not tell the
// format" would send a person looking for the wrong problem.
func detect(source []byte) (string, *Refusal) {
	trimmed := bytes.TrimSpace(source)
	if len(trimmed) == 0 {
		return "", nil
	}
	if trimmed[0] == '{' {
		return FormatJSON, nil
	}
	// Only the opening is compared: folding the case of a whole file to read
	// its first word would copy all of it.
	opening := trimmed
	if len(opening) > len("BEGIN:VCALENDAR") {
		opening = opening[:len("BEGIN:VCALENDAR")]
	}
	upper := bytes.ToUpper(opening)
	if bytes.HasPrefix(upper, []byte("BEGIN:VCALENDAR")) || bytes.HasPrefix(upper, []byte("BEGIN:VTODO")) {
		return FormatICS, nil
	}
	first := string(firstLine(trimmed))
	// A Todoist export names its columns exactly; a header that merely
	// contains those words is some other CSV.
	var overLimit *Refusal
	if delimiter := csvDelimiter(first); delimiter != 0 {
		headers, refusal := splitHeader(first, delimiter)
		overLimit = refusal
		names := map[string]bool{}
		for _, header := range headers {
			names[strings.ToUpper(strings.TrimSpace(header))] = true
		}
		if delimiter == ',' && names["TYPE"] && names["CONTENT"] {
			return FormatTodoist, nil
		}
		// CSV is tried before text: a cell may hold lines that look like a
		// checklist, and a checklist never opens with a header row that
		// names a title column.
		if _, found := suggestColumn(headers, "title"); found {
			return FormatCSV, nil
		}
	}
	if textStructured(string(trimmed)) {
		return FormatText, nil
	}
	return "", overLimit
}

// Token binds a proposal to the exact source bytes, the options, the reader's
// day and zone, the nesting limit and the library revision. The bytes enter
// as their digest, so a caller that has read a source can name its token for
// any revision without hashing the file again.
func Token(source []byte, options Options, env Environment, revision string) string {
	return tokenFor(sha256.Sum256(source), options, env, revision)
}

func tokenFor(digest [sha256.Size]byte, options Options, env Environment, revision string) string {
	columns := make([]string, 0, len(options.Columns))
	for field, column := range options.Columns {
		columns = append(columns, field+"="+column)
	}
	sort.Strings(columns)
	// One JSON array: every part is delimited, so no two inputs can be
	// re-split into the same text.
	settings, _ := json.Marshal([]any{
		tokenVersion, options.Format, options.Into, columns, options.DateOrder,
		env.Today.ISO(), env.Timezone, env.MaxDepth, revision, hex.EncodeToString(digest[:]),
	})
	sum := sha256.Sum256(settings)
	return tokenVersion + "." + hex.EncodeToString(sum[:])
}

// FormatLabel is the name a person reads for a format.
func FormatLabel(format string) string {
	switch format {
	case FormatTodoist:
		return "Todoist CSV"
	case FormatJSON:
		return "interchange JSON"
	case FormatICS:
		return "iCalendar"
	case FormatCSV:
		return "CSV"
	case FormatText:
		return "text checklist"
	}
	return format
}
