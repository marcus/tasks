package importer

import (
	"strings"
	"testing"
)

// A spreadsheet offers three line endings for a CSV file. One of them, the
// old Macintosh one, is a carriage return alone; the row reader takes that
// for text, so the whole file was one header row and "contains no tasks".
// All three are read, in a file whose format is declared or detected.
func TestDelimitedFilesAreReadWithAnyLineEnding(t *testing.T) {
	for _, name := range []string{"todoist-project.csv", "generic.csv"} {
		unix := strings.ReplaceAll(string(fixture(t, name)), "\r\n", "\n")
		want := mustPreview(t, []byte(unix), Options{}, Library{}).Proposal
		for ending, text := range map[string]string{
			"a lone carriage return":          strings.ReplaceAll(unix, "\n", "\r"),
			"a carriage return and line feed": strings.ReplaceAll(unix, "\n", "\r\n"),
		} {
			got, refusal := Preview([]byte(text), Options{}, testEnv, Library{})
			if refusal != nil {
				t.Fatalf("%s ending in %s: %+v", name, ending, refusal)
			}
			if got.Proposal.Format != want.Format || !got.Proposal.FormatDetected || len(got.Proposal.Items) != len(want.Items) {
				t.Fatalf("%s ending in %s: %s with %d items, want %s with %d", name, ending,
					got.Proposal.Format, len(got.Proposal.Items), want.Format, len(want.Items))
			}
			for index, item := range got.Proposal.Items {
				if line(item) != line(want.Items[index]) || item.Line != want.Items[index].Line || item.Notes != want.Items[index].Notes {
					t.Fatalf("%s ending in %s, item %d:\n%s (line %d)\nwant\n%s (line %d)", name, ending, index+1,
						line(item), item.Line, line(want.Items[index]), want.Items[index].Line)
				}
			}
		}
	}
	// Inside quotes a lone carriage return is a line break of the cell, as a
	// line feed is, and a refusal still names the line a person would count.
	notes := mustPreview(t, []byte("title,notes\rA,\"one\rtwo\"\rB,\r"), Options{}, Library{}).Proposal
	if len(notes.Items) != 2 || notes.Items[0].Notes != "one\ntwo" || notes.Items[1].Line != 4 {
		t.Fatalf("a quoted line break: %+v", notes.Items)
	}
	_, refusal := Preview([]byte("title,notes\rA,x\rB,\"open\r"), Options{Format: FormatCSV}, testEnv, Library{})
	if refusal == nil || refusal.Code != RefusalMalformed || refusal.Line != 3 {
		t.Fatalf("a stray quote on the third line: %+v", refusal)
	}
}

// A file whose first row is too wide to be a header is refused for that, by
// name, when the format is detected as when it is declared. "Could not tell
// which format" sends a person looking for the wrong problem.
func TestDetectionNamesTheLimitAHeaderPasses(t *testing.T) {
	wide := []byte("title" + strings.Repeat(",x", MaxColumns) + "\na\n")
	for _, options := range []Options{{}, {Format: FormatCSV}} {
		_, refusal := Preview(wide, options, testEnv, Library{})
		if refusal == nil || refusal.Code != RefusalMalformed || refusal.Line != 1 || !strings.Contains(refusal.Message, "more than 1000 columns") {
			t.Fatalf("1,001 columns with format %q: %+v", options.Format, refusal)
		}
	}
	long := []byte("title," + strings.Repeat("x", MaxRowBytes) + "\na\n")
	if _, refusal := Preview(long, Options{}, testEnv, Library{}); refusal == nil || refusal.Code != RefusalMalformed || !strings.Contains(refusal.Message, "longer than 1048576 bytes") {
		t.Fatalf("a header past the row limit: %+v", refusal)
	}
	// A file that is something else is still read as what it is, and one
	// that is nothing is still told so.
	checklist := []byte("- [ ] " + strings.Repeat("a,", MaxColumns+5) + "b\n- [ ] second\n")
	if plan := mustPreview(t, checklist, Options{}, Library{}); plan.Proposal.Format != FormatText || len(plan.Proposal.Items) != 2 {
		t.Fatalf("a checklist with many commas: %s", plan.Proposal.Format)
	}
	if _, refusal := Preview([]byte("Colour,Weight\nred,4\n"), Options{}, testEnv, Library{}); refusal == nil || refusal.Code != RefusalUnsupportedFormat {
		t.Fatalf("an unknown file: %+v", refusal)
	}
}

// The longest row is 1 MiB of row. Its line ending is not part of it: a row
// of exactly that length was refused when it ended in a carriage return and
// line feed, because the carriage return was counted.
func TestARowOfExactlyTheLimitIsReadWithAnyLineEnding(t *testing.T) {
	head := "title,notes\n"
	row := func(length int) string { return "A," + strings.Repeat("x", length-2) }
	for _, ending := range []string{"\n", "\r\n", "\r", ""} {
		at := head + row(MaxRowBytes) + ending
		if plan := mustPreview(t, []byte(at), Options{Format: FormatCSV}, Library{}); len(plan.Proposal.Items) != 1 || len(plan.Proposal.Items[0].Notes) != MaxRowBytes-2 {
			t.Fatalf("a row of exactly the limit ending in %q was not read", ending)
		}
		// Followed by another row, so the ending is in the middle of the file.
		if ending != "" {
			if plan := mustPreview(t, []byte(at+"B,y"+ending), Options{Format: FormatCSV}, Library{}); len(plan.Proposal.Items) != 2 {
				t.Fatalf("a row of exactly the limit ending in %q, mid-file: %d items", ending, len(plan.Proposal.Items))
			}
		}
		_, refusal := Preview([]byte(head+row(MaxRowBytes+1)+ending), Options{Format: FormatCSV}, testEnv, Library{})
		if refusal == nil || refusal.Code != RefusalMalformed || refusal.Line != 2 || !strings.Contains(refusal.Message, "longer than 1048576 bytes") {
			t.Fatalf("one byte past the limit ending in %q: %+v", ending, refusal)
		}
	}
}
