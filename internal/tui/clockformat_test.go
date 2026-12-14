package tui

import (
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/config"
	"github.com/marcus/tasks/internal/lead"
	"github.com/marcus/tasks/internal/store"
	"github.com/marcus/tasks/internal/temporal"
)

// tasks GH #20: every clock the TUI paints honors time_format, so one panel
// never mixes "17:00" with "5:46p". The harness day is Tuesday 2026-07-14 in
// Etc/UTC. The launch is due today at 17:00 (floating); the review is
// scheduled at 09:30 in Europe/London, which is 08:30 in the reader's zone.
const clockFormatFixture = `{"type":"meta","version":2}
{"type":"section","id":"cccc0001","title":"Projects"}
{"type":"section","id":"cccc0002","parent":"cccc0001","title":"Launch"}
{"type":"task","id":"cccc0003","parent":"cccc0002","state":"NEXT","title":"Ship it","deadline":"2026-07-14","deadline_time":{"local":"17:00"},"delegation":{"kind":"agent","mode":"research","status":"ready","at":"2026-07-14T00:46:44Z"}}
{"type":"task","id":"cccc0004","parent":"cccc0002","state":"TODO","title":"Review it","scheduled":"2026-07-20","scheduled_time":{"local":"09:30","timezone":"Europe/London"}}
{"type":"task","id":"cccc0005","parent":"cccc0002","state":"TODO","title":"Prepare it","scheduled":"2026-07-21","scheduled_time":{"local":"22:00"},"lead":"5h"}
`

func TestEveryTUIClockHonorsTimeFormat(t *testing.T) {
	for _, testCase := range []struct {
		timeFormat int
		// The clocks each surface below must carry, in this format: projected
		// and stored for the deadline and the release, and the delegation stamp.
		due, dueStored, release, releaseStored, stamp string
	}{
		{12, "5:00p", "5:00p", "8:30a", "9:30a", "12:46a"},
		{24, "17:00", "17:00", "08:30", "09:30", "00:46"},
	} {
		t.Run(map[int]string{12: "12-hour", 24: "24-hour"}[testCase.timeFormat], func(t *testing.T) {
			harness := newModelHarness(t, harnessOptions{
				live: clockFormatFixture,
				paths: func(paths *config.Paths) {
					paths.TimeFormat = testCase.timeFormat
				},
			})
			queries := harness.model.ReadModel().Queries()
			item := func(id string) store.Item {
				for _, candidate := range harness.model.ReadModel().Items() {
					if candidate.ID == id {
						return candidate
					}
				}
				t.Fatalf("no item %s", id)
				return store.Item{}
			}
			request := BuildRequest{Styler: PlainStyler{}, Queries: queries}
			other := map[int]string{12: "17:00", 24: "5:00p"}[testCase.timeFormat]

			// The detail panel: the meta line, the deadline row, and the
			// delegation stamp that already honored the setting.
			detail := detailFor(t, harness, "cccc0003")
			for _, want := range []string{
				"due tue 07-14 " + testCase.due,
				"2026-07-14 " + testCase.dueStored + " floating",
				testCase.stamp,
			} {
				if !strings.Contains(detail, want) {
					t.Errorf("the detail panel is missing %q:\n%s", want, detail)
				}
			}
			if strings.Contains(detail, other) {
				t.Errorf("the detail panel mixes in %q:\n%s", other, detail)
			}

			// A fixed-zone value in another zone: the stored spelling and the
			// projection are both clocks.
			review := detailFor(t, harness, "cccc0004")
			want := "2026-07-20 " + testCase.releaseStored + " Europe/London → 2026-07-20 " +
				testCase.release + " Etc/UTC"
			if !strings.Contains(review, want) {
				t.Errorf("the detail panel is missing %q:\n%s", want, review)
			}

			// The agenda's date cell for a deadline due today.
			if cell, _ := dateCell(request, item("cccc0003")); cell != testCase.due {
				t.Errorf("agenda date cell = %q, want %q", cell, testCase.due)
			}
			// The row badge of a task held behind a timed start.
			if marker := badge(request, item("cccc0004")); !strings.Contains(marker, "⏳ "+testCase.release) {
				t.Errorf("availability badge = %q, want the clock %q", marker, testCase.release)
			}

			// The project panel: its next date and its task lines.
			project, found := queries.ProjectView("cccc0002")
			if !found {
				t.Fatal("no project view for Launch")
			}
			panel := strings.Join(BuildProjectDetails(PlainStyler{}, queries, project,
				[]store.Item{item("cccc0003"), item("cccc0004")}, 80).Lines, "\n")
			for _, want := range []string{"2026-07-14 " + testCase.due, "Ship it  " + testCase.dueStored} {
				if !strings.Contains(panel, want) {
					t.Errorf("the project panel is missing %q:\n%s", want, panel)
				}
			}
			if strings.Contains(panel, other) {
				t.Errorf("the project panel mixes in %q:\n%s", other, panel)
			}

			// The flashes that confirm a reschedule or a deferral, and the one
			// that says why a task is unavailable.
			context := harness.model.temporalContext()
			value := &temporal.Value{Date: temporal.Date{Year: 2026, Month: 7, Day: 14}, LocalTime: "17:00"}
			if label := DisplayTemporal(value, context); label != "2026-07-14 "+testCase.due+" floating" {
				t.Errorf("reschedule label = %q", label)
			}
			if _, label := deferChanges("date", value, "Ship it", context); label != "defer until 2026-07-14 "+testCase.due+" floating: Ship it" {
				t.Errorf("defer label = %q", label)
			}
			if flash := harness.model.availabilityFlash("cccc0004"); !strings.Contains(flash, "2026-07-20 "+testCase.releaseStored+" Europe/London") {
				t.Errorf("availability flash = %q", flash)
			}
			// The editor's lead preview names the gate's clock in the reader's
			// format; an export keeps the canonical HH:MM its dates use.
			gate := map[int]string{12: "5:00p", 24: "17:00"}[testCase.timeFormat]
			anchor, _ := queries.ScheduledValue(item("cccc0005"))
			if display, ok := lead.DisplayInstant("5h", anchor, context); !ok ||
				!strings.Contains(display, "opens 2026-07-21 "+gate) {
				t.Errorf("lead preview = %q, want the gate at %s", display, gate)
			}
			if exported := exportMarkdown(item("cccc0005"), nil, queries); !strings.Contains(exported, "opens 2026-07-21 17:00") {
				t.Errorf("the export changed its canonical clock:\n%s", exported)
			}

			// The structured time control in the editor.
			field := temporalField(t, value, harness.model.temporalContext())
			openControl(t, field, value)
			if label := field.rowLabel(temporalRowTime); label != "Time: "+testCase.due {
				t.Errorf("time control row = %q, want %q", label, "Time: "+testCase.due)
			}
		})
	}
}

// A shape the clock reader does not know is painted as stored rather than
// dropped or misread.
func TestWallClockKeepsAnUnreadableValue(t *testing.T) {
	context := temporal.Context{TimeFormat: 12}
	for _, stored := range []string{"", "9", "25:00", "09:60", "soon"} {
		if got := context.WallClock(stored); got != stored {
			t.Errorf("WallClock(%q) = %q, want it unchanged", stored, got)
		}
	}
	if got := context.WallClock("00:05"); got != "12:05a" {
		t.Errorf("WallClock(00:05) = %q, want 12:05a", got)
	}
}
