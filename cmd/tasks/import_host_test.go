package main

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

// wide is text as UTF-16 with a byte order mark, as a spreadsheet saves it.
func wide(text string, order binary.AppendByteOrder) []byte {
	out := order.AppendUint16(nil, 0xfeff)
	for _, unit := range utf16.Encode([]rune(text)) {
		out = order.AppendUint16(out, unit)
	}
	return out
}

func writeImport(t *testing.T, name string, content []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// The engine reads UTF-8 only, and some apps export UTF-16. The format
// document lets a client convert a source that starts with a UTF-16 byte
// order mark, and says the CLI does. The converted bytes are what the token
// binds, so the proposal for a UTF-16 file is the proposal for the same text
// in UTF-8, token included, and it applies. Text that is not whole is
// refused; nothing is replaced by a guess.
func TestImportCLIReadsUTF16WithAByteOrderMark(t *testing.T) {
	dir := seedStore(t, importStoreFixture)
	text := "- [ ] Water the plants 🌱 @due(2027-01-15)\n- [ ] Grüße an Zoë\n"
	plain := importPreviewJSON(t, dir, writeImport(t, "plain.md", []byte(text)))
	for name, order := range map[string]binary.AppendByteOrder{"little endian": binary.LittleEndian, "big endian": binary.BigEndian} {
		file := writeImport(t, "wide.md", wide(text, order))
		preview := importPreviewJSON(t, dir, file)
		if preview.Data.Token != plain.Data.Token || preview.Data.Format != "text" || len(preview.Data.Items) != 2 ||
			preview.Data.Items[0].Title != "Water the plants 🌱" || preview.Data.Items[1].Title != "Grüße an Zoë" {
			t.Fatalf("%s: %+v, want the proposal of the same text in UTF-8 (%s)", name, preview.Data, plain.Data.Token)
		}
		applied := runCLI(t, dir, "import", "apply", file, "--token", preview.Data.Token)
		if applied.status != 0 || !strings.Contains(storeBytes(t, dir), `"title":"Water the plants 🌱"`) {
			t.Fatalf("%s apply: %+v", name, applied)
		}
		if undo := runCLI(t, dir, "undo"); undo.status != 0 || storeBytes(t, dir) != importStoreFixture {
			t.Fatalf("%s undo: %+v", name, undo)
		}
	}

	// Standard input is read the same way.
	previous := os.Stdin
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin = read
	go func() {
		write.Write(wide(text, binary.LittleEndian))
		write.Close()
	}()
	piped := importPreviewJSON(t, dir, "-")
	os.Stdin = previous
	if piped.Data.Token != plain.Data.Token {
		t.Fatal("standard input in UTF-16 is not read as the same text")
	}

	// Not whole: an odd byte, and half of a surrogate pair.
	whole := wide(text, binary.LittleEndian)
	for name, test := range map[string]struct {
		content []byte
		says    string
	}{
		"an odd byte":    {append(append([]byte{}, whole...), 0x41), "an odd number of bytes"},
		"half of a pair": {binary.LittleEndian.AppendUint16(wide("- [ ] A ", binary.LittleEndian), 0xd83c), "half of a surrogate pair"},
		"a low half":     {append(binary.LittleEndian.AppendUint16(wide("- [ ] A ", binary.LittleEndian), 0xdf31), 0x0a, 0x00), "half of a surrogate pair"},
	} {
		refused := runUnchanged2(t, dir, 1, "import", "preview", writeImport(t, "broken.md", test.content))
		if !strings.Contains(refused.stderr, test.says) {
			t.Fatalf("%s: %+v", name, refused)
		}
	}
	// Without the mark nothing is assumed: the bytes go to the engine,
	// which says what they are not.
	unmarked := runUnchanged2(t, dir, 1, "import", "preview", writeImport(t, "unmarked.md", wide(text, binary.LittleEndian)[2:]), "--json")
	if !strings.Contains(unmarked.stdout, `"error":"import_refused"`) {
		t.Fatalf("UTF-16 with no byte order mark: %+v", unmarked)
	}
	// A file far over the limit is refused for its size, as in UTF-8.
	huge := runUnchanged2(t, dir, 1, "import", "preview", writeImport(t, "huge.md", wide(strings.Repeat("- [ ] a task\n", 700000), binary.LittleEndian)), "--json")
	if !strings.Contains(huge.stdout, `"reason":"too_large"`) {
		t.Fatalf("an oversized UTF-16 file: %.300s %.300s", huge.stdout, huge.stderr)
	}
}

// What a host needs to say about a proposal without reading sentences: a
// code on every loss, duplicates counted by kind, the items left out for
// having nothing in them, and where the tasks will show. The human preview says the
// same in words.
func TestImportCLIProposalCountsKindsCodesAndWhereTasksShow(t *testing.T) {
	dir := seedStore(t, importStoreFixture)
	file := writeImport(t, "house.json", []byte(`{"format":"tasks-import/1","items":[
		{"kind":"project","title":"House","children":[{"title":"Paint the door","alarms":[{"offset_seconds":-600}]}]},
		{"title":"Buy stamps"},
		{"title":""},
		{"title":"Call the bank","due":{"date":"2027-01-15"}},
		{"title":"Read the manual"}]}`))
	var document struct {
		Data struct {
			Counts map[string]int
			Items  []struct {
				Title   string
				Losses  []struct{ Code, Field, Reason string }
				Outcome struct {
					State *string
					Dated bool
				}
			}
			Losses []struct {
				Reasons []struct{ Code, Reason string }
			}
			Warnings []struct{ Code, Field, Value, Message string }
		}
	}
	if err := json.Unmarshal([]byte(runUnchanged(t, dir, "import", "preview", file, "--json").stdout), &document); err != nil {
		t.Fatal(err)
	}
	counts := document.Data.Counts
	for name, want := range map[string]int{"items": 5, "duplicates": 2, "duplicate_tasks": 1, "duplicate_projects": 1,
		"duplicates_in_library": 2, "untitled_skipped": 1, "will_create": 3, "will_show_in_inbox": 1, "will_show_by_date": 1} {
		if counts[name] != want {
			t.Errorf("counts.%s = %d, want %d (%v)", name, counts[name], want, counts)
		}
	}
	paint, bank := document.Data.Items[1], document.Data.Items[3]
	if len(paint.Losses) != 1 || paint.Losses[0].Code != "alarm" || paint.Losses[0].Reason != "alarms are not imported; set a reminder after importing" ||
		document.Data.Losses[0].Reasons[0].Code != "alarm" {
		t.Fatalf("the alarm loss: %+v", paint.Losses)
	}
	if bank.Outcome.State == nil || *bank.Outcome.State != "TODO" || !bank.Outcome.Dated || *document.Data.Items[4].Outcome.State != "INBOX" || document.Data.Items[4].Outcome.Dated {
		t.Fatalf("where the tasks show: %+v %+v", bank.Outcome, document.Data.Items[4].Outcome)
	}
	if warnings := document.Data.Warnings; len(warnings) != 1 || warnings[0].Code != "empty_item_skipped" || warnings[0].Value != "1" ||
		warnings[0].Message != "1 item has nothing in it and is not imported: items[2]" {
		t.Fatalf("the empty item: %+v", warnings)
	}

	human := runUnchanged(t, dir, "import", "preview", file).stdout
	for _, want := range []string{
		"Likely duplicates: 1 task and 1 project (2 already in the library, 0 repeated in the file).",
		"Of the tasks written, 1 will be Inbox item and 1 has a date: a dated task is TODO and shows by its date, not in the Inbox.",
		"  ? 1 item has nothing in it and is not imported: items[2]",
		`! alarm "10m0s before" (not imported): alarms are not imported; set a reminder after importing`,
	} {
		if !strings.Contains(human, want) {
			t.Errorf("the preview lacks %q:\n%s", want, human)
		}
	}
	// (The command at the end names this test's own directory.)
	if proposal, _, _ := strings.Cut(human, "Apply exactly"); strings.Contains(proposal, "Tasks") {
		t.Errorf("a sentence of the proposal names the engine:\n%s", human)
	}
}

// A reminder with no title is a task like any other: it is imported as
// "Untitled" with that warning on the item, and keeps its date, its notes and
// what is under it. Only the one with nothing in it is left out, and the file
// says so once under its own code. Applying writes what the preview showed.
func TestImportCLIKeepsAnUntitledItemAndSkipsAnEmptyOne(t *testing.T) {
	dir := seedStore(t, importStoreFixture)
	file := importFile(t, "untitled.json")
	var document struct {
		Data struct {
			Token  string
			Counts map[string]int
			Items  []struct {
				Ref       string
				ParentRef *string `json:"parent_ref"`
				Title     string
				Notes     string
				Deadline  *struct{ Date string }
				Warnings  []struct{ Code, Field, Message string }
			}
			Warnings []struct{ Code, Field, Value, Message string }
		}
	}
	if err := json.Unmarshal([]byte(runUnchanged(t, dir, "import", "preview", file, "--json").stdout), &document); err != nil {
		t.Fatal(err)
	}
	items := document.Data.Items
	titles := []string{}
	for index, item := range items {
		titles = append(titles, item.Title)
		named := len(item.Warnings) == 1 && item.Warnings[0].Code == "untitled" && item.Warnings[0].Field == "title" &&
			item.Warnings[0].Message == `the source has no title for this item; it is imported as "Untitled"`
		if untitled := item.Title == "Untitled"; untitled != named || (!untitled && len(item.Warnings) != 0) {
			t.Errorf("item %d (%s): warnings %+v", index, item.Title, item.Warnings)
		}
	}
	if got := strings.Join(titles, "|"); got != "Untitled|Untitled|Order the frames|Hang the pictures|Untitled|Water the plants" {
		t.Fatalf("items: %s", got)
	}
	if items[0].Deadline == nil || items[0].Deadline.Date != "2027-02-10" || !strings.Contains(items[4].Notes, "Gate code 4471, ask for Dana") ||
		items[2].ParentRef == nil || *items[2].ParentRef != items[1].Ref || items[3].ParentRef == nil || *items[3].ParentRef != items[1].Ref {
		t.Fatalf("what the untitled items keep: %+v", items)
	}
	for name, want := range map[string]int{"items": 6, "untitled_skipped": 1, "will_create": 6, "warnings": 4, "duplicates": 0} {
		if document.Data.Counts[name] != want {
			t.Errorf("counts.%s = %d, want %d", name, document.Data.Counts[name], want)
		}
	}
	if warnings := document.Data.Warnings; len(warnings) != 1 || warnings[0].Code != "empty_item_skipped" || warnings[0].Value != "1" || warnings[0].Field != "" ||
		warnings[0].Message != "1 item has nothing in it and is not imported: items[3]" {
		t.Fatalf("the empty item: %+v", warnings)
	}
	human := runUnchanged(t, dir, "import", "preview", file).stdout
	for _, want := range []string{
		"  ? 1 item has nothing in it and is not imported: items[3]",
		`? the source has no title for this item; it is imported as "Untitled"`,
	} {
		if !strings.Contains(human, want) {
			t.Errorf("the preview lacks %q:\n%s", want, human)
		}
	}

	if applied := runCLI(t, dir, "import", "apply", file, "--token", document.Data.Token, "--json"); applied.status != 0 || !strings.Contains(applied.stdout, `"created_tasks":6`) {
		t.Fatalf("apply: %+v", applied)
	}
	untitled, parent, under := 0, "", 0
	rows := []map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(storeBytes(t, dir)), "\n") {
		row := map[string]any{}
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	for index, row := range rows {
		if row["title"] != "Untitled" {
			continue
		}
		untitled++
		if index+1 < len(rows) && rows[index+1]["title"] == "Order the frames" {
			parent, _ = row["id"].(string)
		}
	}
	for _, row := range rows {
		if parent != "" && row["parent"] == parent {
			under++
		}
	}
	if untitled != 3 || under != 2 {
		t.Fatalf("%d untitled tasks and %d under the one with children:\n%s", untitled, under, storeBytes(t, dir))
	}
	if undo := runCLI(t, dir, "undo"); undo.status != 0 || storeBytes(t, dir) != importStoreFixture {
		t.Fatalf("undo: %+v", undo)
	}
}
