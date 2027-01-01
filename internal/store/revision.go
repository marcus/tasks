package store

import (
	"bytes"
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"encoding/json"
	"github.com/marcus/tasks/internal/checklist"
	"github.com/marcus/tasks/internal/ranks"
	"hash"
	"sort"
	"sync"

	"github.com/marcus/tasks/internal/record"
)

// deferTag is the tag whose presence is a semantic value of its own: it hides
// a task, so it belongs in the revision alongside the dates.
const deferTag = "defer"

// revisionOwnFields is EditSnapshot::FIELDS minus :location, in that order.
// Location is not an own field — it has its own fingerprint — but the ORDER of
// the rest is load-bearing: the digest is taken over a JSON array of
// [name, value] pairs, so a reordering changes every token in the store.
var revisionOwnFields = []string{
	"title", "priority", "deferred", "scheduled", "deadline", "recurrence",
	"lead", "contexts", "tags", "body", "state",
}

var (
	jsonNull  = json.RawMessage("null")
	jsonTrue  = json.RawMessage("true")
	jsonFalse = json.RawMessage("false")
)

// StoreRevisionForContents is the content-derived global revision: a digest of
// the exact bytes of both files, length-prefixed so that no pair of contents
// can be re-split into another pair with the same digest. An absent file
// contributes the length -1, which no present file can spell.
//
// It is produced for invalid bytes too, and that is the honest answer: the
// token is a digest of bytes, not an assertion that they parse.
func StoreRevisionForContents(live, archive []byte) string {
	if token, ok := storeRevisionMemo.lookup(live, archive); ok {
		return token
	}
	token := storeRevisionDigest(live, archive)
	storeRevisionMemo.remember(live, archive, token)
	return token
}

// storeRevisionMemo keeps the last two store tokens with private copies of the
// exact bytes they digest: comparing 10 MB is several times cheaper than
// hashing it, and a long-lived engine asks for the same token on every
// request. Content is the key; absent and empty stay distinct.
var storeRevisionMemo revisionMemo

type revisionMemo struct {
	sync.Mutex
	slots [2]revisionSlot
	next  int
}

type revisionSlot struct {
	live, archive []byte
	token         string
}

func sameContent(cached, current []byte) bool {
	return (cached == nil) == (current == nil) && bytes.Equal(cached, current)
}

func (m *revisionMemo) lookup(live, archive []byte) (string, bool) {
	m.Lock()
	defer m.Unlock()
	for _, slot := range m.slots {
		if slot.token != "" && sameContent(slot.live, live) && sameContent(slot.archive, archive) {
			return slot.token, true
		}
	}
	return "", false
}

func (m *revisionMemo) remember(live, archive []byte, token string) {
	own := func(content []byte) []byte {
		if content == nil {
			return nil
		}
		return append([]byte{}, content...)
	}
	slot := revisionSlot{live: own(live), archive: own(archive), token: token}
	m.Lock()
	defer m.Unlock()
	m.slots[m.next] = slot
	m.next = (m.next + 1) % len(m.slots)
}

func storeRevisionDigest(live, archive []byte) string {
	digest := sha256.New()
	for _, content := range [][]byte{live, archive} {
		var header [8]byte
		if content == nil {
			for index := range header {
				header[index] = 0xff
			}
			digest.Write(header[:])
			continue
		}
		size := uint64(len(content))
		for index := 0; index < 8; index++ {
			header[index] = byte(size >> (8 * (7 - index)))
		}
		digest.Write(header[:])
		digest.Write(content)
	}
	return "s1." + hex.EncodeToString(digest.Sum(nil))
}

// taskRevisions computes every task's revision in one pass. The sibling index
// is built once for the whole pass: the per-task inline sibling scan made
// every snapshot build quadratic in list size, and it must yield the exact id
// list that scan produced or one task would carry different revisions
// depending on which path built it.
func taskRevisions(records []record.Record) (map[string]string, error) {
	siblings := siblingIDsByParent(records)
	revisions := map[string]string{}
	for index, parsed := range records {
		if stringField(parsed, "type") != "task" {
			continue
		}
		id := fieldRaw(parsed, "id")
		if !truthy(id) {
			continue
		}
		revision, err := taskRevision(records, index, siblings)
		if err != nil {
			return nil, err
		}
		key, err := canonical(id)
		if err != nil {
			return nil, err
		}
		revisions[string(key)] = revision
	}
	return revisions, nil
}

// taskRevisionsKeyed is taskRevisions, reusing tokens from an earlier
// computation where a task's inputs are provably the same bytes. A task's
// revision reads exactly three things: its own record (own fields, ranks), the
// records of its subtree (structure and lifecycle), and its parent's ordered
// sibling id list (the location prefix). The key is the SHA-256 state after
// that prefix, which has a fixed length, followed by the SHA-256 of the raw
// bytes of the subtree's lines, so equal keys mean equal inputs. subtree supplies those
// bytes for records [start, end); with no subtree nothing is keyed. Errors are
// never memoized: a key is recorded only for a token that was produced.
func taskRevisionsKeyed(records []record.Record, subtree func(start, end int) []byte,
	prior map[string]string) (map[string]string, map[string]string, error) {
	if subtree == nil {
		revisions, err := taskRevisions(records)
		return revisions, nil, err
	}
	siblings := siblingIDsByParent(records)
	revisions := make(map[string]string, len(records))
	memo := make(map[string]string, len(records))
	for index, parsed := range records {
		if stringField(parsed, "type") != "task" {
			continue
		}
		id := fieldRaw(parsed, "id")
		if !truthy(id) {
			continue
		}
		memoKey := ""
		if parent, err := canonical(fieldRaw(parsed, "parent")); err == nil {
			if state, err := siblings.prefixState(parent); err == nil {
				// The subtree enters the key as its SHA-256, so a key stays
				// fixed-size however deep the task's subtree is.
				span := sha256.Sum256(subtree(index, subtreeEnd(records, index)))
				memoKey = string(state) + string(span[:])
			}
		}
		revision, reused := prior[memoKey]
		if memoKey == "" || !reused {
			var err error
			if revision, err = taskRevision(records, index, siblings); err != nil {
				return nil, nil, err
			}
		}
		if memoKey != "" {
			memo[memoKey] = revision
		}
		key, err := canonical(id)
		if err != nil {
			return nil, nil, err
		}
		revisions[string(key)] = revision
	}
	return revisions, memo, nil
}

// taskRevision keeps the three semantic components separate so a title-only
// update can ignore a sibling-list change while a move or a cascade still
// invalidates. Dates are normalized before hashing so equivalent snapshots
// never depend on serialization details.
func taskRevision(records []record.Record, index int, siblings siblingIndex) (string, error) {
	parsed := records[index]
	values, err := editValues(parsed)
	if err != nil {
		return "", err
	}
	// The own digest is over a JSON array of [name, value] pairs. It is
	// written straight into one buffer rather than assembled from nested
	// arrays; the bytes are the same.
	buffer := make([]byte, 0, 512)
	buffer = append(buffer, '[')
	pair := func(name string, value json.RawMessage) {
		if len(buffer) > 1 {
			buffer = append(buffer, ',')
		}
		buffer = append(buffer, '[')
		buffer = appendJSONString(buffer, name)
		buffer = append(buffer, ',')
		buffer = append(buffer, value...)
		buffer = append(buffer, ']')
	}
	for at, field := range revisionOwnFields {
		pair(field, values[at])
	}
	// Time metadata is part of the task's own semantic value: a stale zone or
	// time edit must fail exactly like a stale date edit. Stored objects only —
	// never derived instants, so a tzdata update cannot invalidate revisions.
	for _, field := range []string{"scheduled_time", "deadline_time", record.DelegationField} {
		raw := fieldRaw(parsed, field)
		if field == record.DelegationField {
			// A progress line must not make an editor someone has open stale.
			// Nor may the respelling that comes with it, of what an older Tasks
			// wrote as strings.
			if text, err := record.NestedCanonical(field, raw); err == nil {
				raw = json.RawMessage(text)
			}
			raw = record.WithoutProgress(raw)
		}
		value, err := revisionValue(raw)
		if err != nil {
			return "", err
		}
		pair(field, value)
	}
	// The stored formal links are an own field too: without them, two clients
	// replacing the list under the same If-Match would both succeed and the
	// second would silently drop the first one's links.
	links, err := linksRevisionValue(fieldRaw(parsed, "links"))
	if err != nil {
		return "", err
	}
	pair("links", links)
	// The checklist is an own field (ADR 0018) for the same reason. Absent
	// and empty are one value and leave the digest as it was before the field
	// existed, so revisions of tasks without one don't change.
	if items, _ := checklist.Parse(fieldRaw(parsed, "checklist")); len(items) > 0 {
		pair("checklist", checklist.Encode(items))
	}
	for _, key := range []string{"recur_anchor", "flow", "flow_origin", "weather_hold"} {
		if parsed.Has(key) {
			pair(key, fieldRaw(parsed, key))
		}
	}
	if parsed.Has("chain") {
		pair("chain", fieldRaw(parsed, "chain"))
	}
	buffer = append(buffer, ']')
	own := semanticDigest(buffer)

	location, err := locationFingerprint(records, index, siblings)
	if err != nil {
		return "", err
	}
	lifecycle, err := lifecycleFingerprint(records, index)
	if err != nil {
		return "", err
	}
	return "v1." + own + "." + location + "." + lifecycle, nil
}

// appendJSONString is append(out, jsonString(value)...).
func appendJSONString(out []byte, value string) []byte {
	for index := 0; index < len(value); index++ {
		if char := value[index]; char == '"' || char == '\\' || char < 0x20 {
			return append(out, jsonString(value)...)
		}
	}
	out = append(out, '"')
	out = append(out, value...)
	return append(out, '"')
}

// editValues is the field-owned semantic view a revision digests. Every value
// is already in its revision spelling, so the caller only assembles them.
func editValues(parsed record.Record) ([11]json.RawMessage, error) {
	var values [11]json.RawMessage
	tags := semanticTags(parsed)
	contexts := []string{}
	ordinary := []string{}
	deferred := false
	for _, tag := range tags {
		switch {
		case len(tag) > 0 && tag[0] == '@':
			contexts = append(contexts, tag)
		case tag == deferTag:
			deferred = true
		default:
			ordinary = append(ordinary, tag)
		}
	}

	// Indexes follow revisionOwnFields: title, priority, deferred, scheduled,
	// deadline, recurrence, lead, contexts, tags, body, state. The decoded
	// members are read in the order the errors must surface in.
	for _, field := range []struct {
		at  int
		key string
	}{{0, "title"}, {1, "priority"}, {5, "recur"}, {6, "lead"}, {10, "state"}} {
		value, err := revisionValue(fieldRaw(parsed, field.key))
		if err != nil {
			return values, err
		}
		values[field.at] = value
	}
	values[2] = jsonFalse
	if deferred {
		values[2] = jsonTrue
	}
	values[3] = dateValue(fieldRaw(parsed, "scheduled"))
	values[4] = dateValue(fieldRaw(parsed, "deadline"))
	values[7] = stringArray(contexts)
	values[8] = stringArray(ordinary)
	body, _ := decodeString(fieldRaw(parsed, "body"))
	values[9] = jsonString(body)
	return values, nil
}

// locationFingerprint answers "where does this task sit", which is what an
// If-Match on a move has to guard: the parent, the parent's full sibling list,
// and the shape of the subtree underneath.
//
// The digest is over [parent, [siblings...], [structural...], ranks?]. Every
// child of one parent shares the "[parent,[siblings...]" prefix, so the index
// hashes it once and each sibling resumes from that state: building every
// task's revision stays linear in the store (daymark GH #43). The bytes hashed
// are exactly the ones the joined array spelled, so no token changes.
func locationFingerprint(records []record.Record, index int, siblings siblingIndex) (string, error) {
	parsed := records[index]
	end := subtreeEnd(records, index)
	structural := make([]json.RawMessage, 0, end-index)
	for _, child := range records[index:end] {
		triple, err := canonicalAll(fieldRaw(child, "type"), fieldRaw(child, "id"), fieldRaw(child, "parent"))
		if err != nil {
			return "", err
		}
		structural = append(structural, jsonArray(triple...))
	}
	parent, err := canonical(fieldRaw(parsed, "parent"))
	if err != nil {
		return "", err
	}
	digest, err := siblings.prefix(parent)
	if err != nil {
		return "", err
	}
	digest.Write([]byte{','})
	digest.Write(jsonArray(structural...))
	// A task's ranks are where it sits in views ordered apart from the file
	// (ADR 0019), so a reorder changes this component and never the task's own
	// fields: an edit or a drag in flight stays good. A task without ranks
	// keeps the digest it had before the field existed.
	if values, _ := ranks.Parse(fieldRaw(parsed, ranks.Field)); len(values) > 0 {
		encoded, err := canonical(ranks.Encode(values))
		if err != nil {
			return "", err
		}
		digest.Write([]byte{','})
		digest.Write(jsonArray(jsonString(ranks.Field), encoded))
	}
	digest.Write([]byte{']'})
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// lifecycleFingerprint answers "what state is this subtree in", which is what
// a cascading close has to guard.
func lifecycleFingerprint(records []record.Record, index int) (string, error) {
	end := subtreeEnd(records, index)
	// A JSON array with one array per task in the subtree, written into one
	// buffer; the bytes are those of the nested arrays it once assembled.
	buffer := make([]byte, 0, 256)
	buffer = append(buffer, '[')
	first := true
	for _, child := range records[index:end] {
		if stringField(child, "type") != "task" {
			continue
		}
		fields, err := canonicalAll(
			fieldRaw(child, "id"), fieldRaw(child, "parent"), fieldRaw(child, "state"),
			fieldRaw(child, "closed"), fieldRaw(child, "scheduled"), fieldRaw(child, "scheduled_time"),
			fieldRaw(child, "deadline"), fieldRaw(child, "deadline_time"), fieldRaw(child, "recur"), fieldRaw(child, "recur_anchor"),
		)
		if err != nil {
			return "", err
		}
		deferred := jsonFalse
		for _, tag := range semanticTags(child) {
			if tag == deferTag {
				deferred = jsonTrue
				break
			}
		}
		for _, key := range []string{"flow", "flow_origin", "weather_hold"} {
			if child.Has(key) {
				fields = append(fields, jsonArray(jsonString(key), fieldRaw(child, key)))
			}
		}
		if child.Has("chain") {
			// Two same-day turns can restore the same state and dates. The
			// completion log distinguishes them even in a state-only baseline.
			fields = append(fields, fieldRaw(child, "chain"), jsonString(child.String("body")))
		}
		// Completing a task accepts the result waiting on it, so a result or a
		// claim that changed since is a different decision.
		if result := record.HandoverJSON(fieldRaw(child, DelegationField), record.ResultField); result != nil {
			fields = append(fields, jsonArray(jsonString(record.ResultField), result))
		}
		if !first {
			buffer = append(buffer, ',')
		}
		first = false
		buffer = append(buffer, '[')
		for _, field := range fields {
			buffer = append(buffer, field...)
			buffer = append(buffer, ',')
		}
		buffer = append(buffer, deferred...)
		buffer = append(buffer, ']')
	}
	buffer = append(buffer, ']')
	return semanticDigest(buffer), nil
}

// subtreeEnd is the index just past the subtree rooted at records[index]. The
// DFS pre-order invariant guarantees a subtree is contiguous, so extending
// while the next record's parent is inside the subtree finds it in one scan.
func subtreeEnd(records []record.Record, index int) int {
	// A leaf, the common case, needs no set: the scan below stops at once
	// unless the next record's parent is this record's own id.
	if next := index + 1; next < len(records) {
		parent := fieldRaw(records[next], "parent")
		if !truthy(parent) {
			return next
		}
		own, ownErr := canonical(fieldRaw(records[index], "id"))
		key, err := canonical(parent)
		if err != nil || ownErr != nil || !bytes.Equal(key, own) {
			return next
		}
	} else {
		return index + 1
	}
	ids := map[string]bool{}
	if key, err := canonical(fieldRaw(records[index], "id")); err == nil {
		ids[string(key)] = true
	}
	end := index + 1
	for end < len(records) {
		parent := fieldRaw(records[end], "parent")
		if !truthy(parent) {
			break
		}
		key, err := canonical(parent)
		if err != nil || !ids[string(key)] {
			break
		}
		if id, err := canonical(fieldRaw(records[end], "id")); err == nil {
			ids[string(id)] = true
		}
		end++
	}
	return end
}

// siblingIndex maps a canonical parent to its children's canonical ids, in
// file order, with the hashed location prefix they share built on first use.
type siblingIndex map[string]*siblingList

type siblingList struct {
	ids []json.RawMessage
	// state is the marshaled SHA-256 state after "[parent,[ids...]".
	state []byte
}

// prefix returns a digest that has already consumed "[parent,[siblings...]",
// the start of every location fingerprint under that parent.
func (index siblingIndex) prefix(parent json.RawMessage) (hash.Hash, error) {
	list := index[string(parent)]
	if list == nil {
		// A parent with no listed children (a task whose id is null) still
		// hashes an empty sibling list, as the joined array did.
		list = &siblingList{}
		index[string(parent)] = list
	}
	digest := sha256.New()
	if list.state == nil {
		digest.Write([]byte{'['})
		digest.Write(parent)
		digest.Write([]byte{','})
		digest.Write(jsonArray(list.ids...))
		state, err := digest.(encoding.BinaryMarshaler).MarshalBinary()
		if err != nil {
			return nil, err
		}
		list.state = state
		return digest, nil
	}
	if err := digest.(encoding.BinaryUnmarshaler).UnmarshalBinary(list.state); err != nil {
		return nil, err
	}
	return digest, nil
}

// prefixState is the marshaled SHA-256 state after "[parent,[siblings...]",
// a fixed-length value that identifies the prefix bytes.
func (index siblingIndex) prefixState(parent json.RawMessage) ([]byte, error) {
	if _, err := index.prefix(parent); err != nil {
		return nil, err
	}
	return index[string(parent)].state, nil
}

// siblingIDsFor is siblingIDsByParent narrowed to the one list a single
// task's location fingerprint reads: its own parent's. That list holds the
// same ids in the same order, so the prefix it hashes is the same.
func siblingIDsFor(records []record.Record, index int) siblingIndex {
	siblings := siblingIndex{}
	target, err := canonical(fieldRaw(records[index], "parent"))
	if err != nil {
		return siblings
	}
	for _, parsed := range records {
		id := fieldRaw(parsed, "id")
		if id == nil || string(id) == "null" {
			continue
		}
		parent, err := canonical(fieldRaw(parsed, "parent"))
		if err != nil || !bytes.Equal(parent, target) {
			continue
		}
		value, err := canonical(id)
		if err != nil {
			continue
		}
		list := siblings[string(parent)]
		if list == nil {
			list = &siblingList{}
			siblings[string(parent)] = list
		}
		list.ids = append(list.ids, value)
	}
	return siblings
}

func siblingIDsByParent(records []record.Record) siblingIndex {
	index := siblingIndex{}
	for _, parsed := range records {
		id := fieldRaw(parsed, "id")
		if id == nil || string(id) == "null" {
			continue
		}
		parent, err := canonical(fieldRaw(parsed, "parent"))
		if err != nil {
			continue
		}
		value, err := canonical(id)
		if err != nil {
			continue
		}
		list := index[string(parent)]
		if list == nil {
			list = &siblingList{}
			index[string(parent)] = list
		}
		list.ids = append(list.ids, value)
	}
	return index
}

// revisionValue normalizes a value before it is hashed: an object becomes a
// key-sorted list of pairs, so two equivalent snapshots can never depend on
// the order a writer happened to serialize its members in.
func revisionValue(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return jsonNull, nil
	}
	switch trimmed[0] {
	case '{':
		fields, err := record.Fields(trimmed)
		if err != nil {
			return nil, err
		}
		sort.SliceStable(fields, func(left, right int) bool { return fields[left].Key < fields[right].Key })
		pairs := make([]json.RawMessage, 0, len(fields))
		for _, field := range fields {
			value, err := revisionValue(field.Value)
			if err != nil {
				return nil, err
			}
			pairs = append(pairs, jsonArray(jsonString(field.Key), value))
		}
		return jsonArray(pairs...), nil
	case '[':
		var elements []json.RawMessage
		if err := json.Unmarshal(trimmed, &elements); err != nil {
			return nil, err
		}
		values := make([]json.RawMessage, 0, len(elements))
		for _, element := range elements {
			value, err := revisionValue(element)
			if err != nil {
				return nil, err
			}
			values = append(values, value)
		}
		return jsonArray(values...), nil
	default:
		return canonical(trimmed)
	}
}

// linksRevisionValue is the stored formal-link list in revision spelling. An
// absent, null, or empty list are one value — emission omits an empty list, so
// a write that clears the links must not read back as a different revision
// from a task that never had any.
func linksRevisionValue(raw json.RawMessage) (json.RawMessage, error) {
	value, err := revisionValue(raw)
	if err != nil {
		return nil, err
	}
	if string(value) == "null" {
		return json.RawMessage("[]"), nil
	}
	return value, nil
}

// dateValue is `revision_value(to_date(...))`: a parseable ISO date in its
// normalized spelling, and null for anything else. A malformed date never
// reaches here on a valid store — Check refuses the store first — so the
// tolerance is only what keeps a reader from crashing on one.
func dateValue(raw json.RawMessage) json.RawMessage {
	value, ok := decodeString(raw)
	if !ok || !validISODate(value) {
		return jsonNull
	}
	return jsonString(value)
}

func validISODate(value string) bool {
	if len(value) != 10 || value[4] != '-' || value[7] != '-' {
		return false
	}
	digits := func(text string) (int, bool) {
		number := 0
		for index := 0; index < len(text); index++ {
			if text[index] < '0' || text[index] > '9' {
				return 0, false
			}
			number = number*10 + int(text[index]-'0')
		}
		return number, true
	}
	year, yearOK := digits(value[0:4])
	month, monthOK := digits(value[5:7])
	day, dayOK := digits(value[8:10])
	if !yearOK || !monthOK || !dayOK || month < 1 || month > 12 || day < 1 {
		return false
	}
	lengths := [...]int{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}
	limit := lengths[month-1]
	if month == 2 && (year%4 == 0 && (year%100 != 0 || year%400 == 0)) {
		limit = 29
	}
	return day <= limit
}

// semanticTags is the tag list as the domain reads it: an array of strings,
// with anything else dropped rather than crashing a reader Check has yet to
// warn about.
func semanticTags(parsed record.Record) []string {
	raw := fieldRaw(parsed, "tags")
	if raw == nil {
		return nil
	}
	var elements []json.RawMessage
	if json.Unmarshal(raw, &elements) != nil {
		return nil
	}
	tags := make([]string, 0, len(elements))
	for _, element := range elements {
		if value, ok := decodeString(element); ok {
			tags = append(tags, value)
		}
	}
	return tags
}

func semanticDigest(value json.RawMessage) string {
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:])
}

// canonical re-emits one raw JSON value in Ruby's JSON.generate spelling. An
// absent value is null, which is what a missing Hash key reads as.
func canonical(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return jsonNull, nil
	}
	// A plain string is its own canonical spelling (record.PlainString); the
	// result aliases raw, which every caller only reads.
	if record.IsPlainString(trimmed) {
		return trimmed[:len(trimmed):len(trimmed)], nil
	}
	var out bytes.Buffer
	if err := record.EncodeJSON(&out, trimmed); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func canonicalAll(values ...json.RawMessage) ([]json.RawMessage, error) {
	out := make([]json.RawMessage, 0, len(values))
	for _, value := range values {
		canonicalized, err := canonical(value)
		if err != nil {
			return nil, err
		}
		out = append(out, canonicalized)
	}
	return out, nil
}

func jsonArray(elements ...json.RawMessage) json.RawMessage {
	size := 2 + len(elements)
	for _, element := range elements {
		size += len(element)
	}
	out := make([]byte, 0, size)
	out = append(out, '[')
	for index, element := range elements {
		if index > 0 {
			out = append(out, ',')
		}
		out = append(out, element...)
	}
	return append(out, ']')
}

func jsonString(value string) json.RawMessage {
	plain := true
	for index := 0; index < len(value); index++ {
		if char := value[index]; char == '"' || char == '\\' || char < 0x20 {
			plain = false
			break
		}
	}
	if plain {
		out := make([]byte, 0, len(value)+2)
		out = append(out, '"')
		out = append(out, value...)
		return append(out, '"')
	}
	var out bytes.Buffer
	record.EncodeString(&out, value)
	return out.Bytes()
}

func stringArray(values []string) json.RawMessage {
	elements := make([]json.RawMessage, 0, len(values))
	for _, value := range values {
		elements = append(elements, jsonString(value))
	}
	return jsonArray(elements...)
}

// fieldRaw reads a record member. The LAST occurrence wins, because a Ruby
// Hash built from a duplicated JSON key holds the last value.
func fieldRaw(parsed record.Record, key string) json.RawMessage {
	var found json.RawMessage
	for _, field := range parsed.Fields {
		if field.Key == key {
			found = field.Value
		}
	}
	return found
}

func stringField(parsed record.Record, key string) string {
	value, _ := decodeString(fieldRaw(parsed, key))
	return value
}

func decodeString(raw json.RawMessage) (string, bool) {
	if value, plain := record.PlainString(raw); plain {
		return value, true
	}
	var value string
	if raw == nil || json.Unmarshal(raw, &value) != nil {
		return "", false
	}
	return value, true
}

// truthy is Ruby's truthiness over a JSON value: everything but nil and false.
func truthy(raw json.RawMessage) bool {
	trimmed := string(bytes.TrimSpace(raw))
	return trimmed != "" && trimmed != "null" && trimmed != "false"
}
