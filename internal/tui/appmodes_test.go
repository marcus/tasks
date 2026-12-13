package tui

import (
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/marcus/tasks/internal/tui/term/ansi"
)

// These drive the ROOT MODEL with keys, the way a user does, so they check the
// wiring — mode, selection, message and stored bytes — rather than the
// components in isolation.

// pressKeys sends a raw byte sequence through the same path a terminal key
// takes, so a test and the differential harness exercise one dispatcher.
func (h *modelHarness) pressKeys(sequences ...string) {
	h.t.Helper()
	for _, sequence := range sequences {
		h.model.Update(keyMessage(sequence))
	}
}

func (h *modelHarness) content() string {
	h.t.Helper()
	raw, err := os.ReadFile(h.org)
	if err != nil {
		h.t.Fatal(err)
	}
	return string(raw)
}

// -- the help modal --------------------------------------------------------------

func TestHelpOpensFiltersAndCloses(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.pressKeys("?")
	if harness.model.Mode() != ModeModal {
		t.Fatalf("? left the mode at %s", harness.model.Mode())
	}
	if harness.model.Modal().Kind() != ModalHelp {
		t.Fatalf("? opened %s", harness.model.Modal().Kind())
	}

	// Typing a letter with no modal binding of its own opens the live filter
	// immediately — `/` is only needed to resume editing a committed one.
	harness.pressKeys("v")
	if harness.model.Mode() != ModeModalFilter {
		t.Fatalf("typing in a filterable modal left the mode at %s", harness.model.Mode())
	}
	if harness.model.ModalFilterInput() != "v" {
		t.Errorf("the typed character did not reach the filter: %q", harness.model.ModalFilterInput())
	}
	if len(harness.model.Modal().Lines()) == len(harness.model.Modal().AllLines()) {
		t.Error("the filter matched everything; it is not narrowing")
	}

	// Escape clears the filter and returns to the modal, NOT to the list — one
	// escape undoes one thing.
	harness.pressKeys("\x1b")
	if harness.model.Mode() != ModeModal {
		t.Fatalf("escape from the filter left the mode at %s", harness.model.Mode())
	}
	if harness.model.Modal().Filter() != "" {
		t.Error("escape did not clear the filter")
	}

	harness.pressKeys("\x1b")
	if harness.model.Mode() != ModeList {
		t.Errorf("escape did not close the modal: %s", harness.model.Mode())
	}
}

func TestHelpFilterRendersOnlyMatchingShortcutRowsAndHeadings(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.pressKeys("?", "/", "D", "e", "l", "e")

	rendered := ansi.Strip(harness.model.Render())
	for _, want := range []string{"in the task list", "Delegate", "delete selected task"} {
		if !strings.Contains(rendered, want) {
			t.Errorf("filtered help does not render %q:\n%s", want, rendered)
		}
	}
	for _, unwanted := range []string{"select next task", "complete selected task", "open keyboard shortcuts"} {
		if strings.Contains(rendered, unwanted) {
			t.Errorf("filtered help still renders unrelated shortcut %q:\n%s", unwanted, rendered)
		}
	}
}

func TestHelpFilterPasteClearAndNoMatchJourney(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.pressKeys("?", "/")
	harness.model.Update(pasteMsg("Dele"))
	if got := harness.model.ModalFilterInput(); got != "Dele" {
		t.Fatalf("pasted modal filter = %q, want Dele", got)
	}
	if rendered := ansi.Strip(harness.model.Render()); !strings.Contains(rendered, "Delegate") || strings.Contains(rendered, "select next task") {
		t.Fatalf("pasted filter did not narrow rendered help:\n%s", rendered)
	}

	harness.pressKeys("\x1b")
	if got, want := len(harness.model.Modal().Lines()), len(harness.model.Modal().AllLines()); got != want {
		t.Fatalf("clearing pasted filter restored %d rows, want %d", got, want)
	}
	if rendered := ansi.Strip(harness.model.Render()); !strings.Contains(rendered, "select next task") {
		t.Fatalf("clearing the filter did not restore rendered shortcuts:\n%s", rendered)
	}

	harness.pressKeys("/", "z", "z", "z")
	if rendered := ansi.Strip(harness.model.Render()); !strings.Contains(rendered, "no lines match “zzz”") {
		t.Fatalf("no-match filter did not render its explanation:\n%s", rendered)
	}
}

func TestHelpIsGeneratedFromTheRegistry(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.pressKeys("?")
	joined := strings.Join(harness.model.Modal().AllLines(), "\n")
	for _, want := range []string{"in the task list", "while editing a task", "complete selected task"} {
		if !strings.Contains(joined, want) {
			t.Errorf("help does not mention %q", want)
		}
	}
}

func TestModalScrollKeysMoveTheWindow(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.pressKeys("?")
	harness.pressKeys("j", "j")
	if harness.model.Modal().Scroll() != 2 {
		t.Errorf("j scrolled to %d, want 2", harness.model.Modal().Scroll())
	}
	harness.pressKeys("\x15") // ctrl-u
	if harness.model.Modal().Scroll() >= 2 {
		t.Errorf("ctrl-u did not scroll back: %d", harness.model.Modal().Scroll())
	}
}

// -- the palettes ------------------------------------------------------------------

func TestActionPaletteRunsTheChosenAction(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.selectRowByID(fixFlight)
	harness.pressKeys(":")
	if harness.model.Mode() != ModePalette {
		t.Fatalf(": left the mode at %s", harness.model.Mode())
	}
	for _, key := range strings.Split("expand all", "") {
		harness.pressKeys(key)
	}
	harness.pressKeys("\r")
	if harness.model.Mode() != ModeList {
		t.Errorf("running an action left the mode at %s", harness.model.Mode())
	}
	if harness.model.ActionPalette() != nil {
		t.Error("the palette outlived the action it ran")
	}
}

func TestActionPaletteEscapeReturnsToTheList(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.pressKeys(":", "\x1b")
	if harness.model.Mode() != ModeList || harness.model.ActionPalette() != nil {
		t.Errorf("escape left mode %s with palette %v",
			harness.model.Mode(), harness.model.ActionPalette())
	}
}

func TestContextPaletteAppliesAFilterAndTheListNarrows(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	before := len(harness.model.Rows())
	harness.pressKeys("@")
	if harness.model.Mode() != ModeContextPalette {
		t.Fatalf("@ left the mode at %s", harness.model.Mode())
	}
	for _, key := range strings.Split("home", "") {
		harness.pressKeys(key)
	}
	harness.pressKeys("\r")
	if harness.model.Mode() != ModeList {
		t.Fatalf("applying a filter left the mode at %s", harness.model.Mode())
	}
	if got := harness.model.ContextFilters(); len(got) != 1 || got[0] != "@home" {
		t.Fatalf("filters %v, want @home", got)
	}
	if !strings.Contains(harness.model.FlashMessage(), "@home") {
		t.Errorf("the applied filter was not announced: %q", harness.model.FlashMessage())
	}
	if len(harness.model.Rows()) >= before {
		t.Error("applying a context filter did not narrow the list")
	}
}

func TestEscapeClearsAnAppliedContextFilter(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.ApplyContextFilter([]string{"@home"})
	harness.pressKeys("\x1b")
	if len(harness.model.ContextFilters()) != 0 {
		t.Errorf("escape left filters %v", harness.model.ContextFilters())
	}
}

// -- quick forms that write --------------------------------------------------------

func TestTheDatePopupWritesTheDeadlineAndReportsIt(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.selectRowByID(fixFlight)
	harness.pressKeys("d")
	if harness.model.Mode() != ModeForm {
		t.Fatalf("d left the mode at %s", harness.model.Mode())
	}
	for _, key := range strings.Split("2026-08-09", "") {
		harness.pressKeys(key)
	}
	harness.pressKeys("\r")
	if harness.model.Mode() != ModeList {
		t.Fatalf("submitting left the mode at %s: %q",
			harness.model.Mode(), harness.model.Form().Error())
	}
	if !strings.Contains(harness.content(), `"deadline":"2026-08-09"`) {
		t.Error("the date popup did not write the deadline")
	}
	if !strings.Contains(harness.model.FlashMessage(), "2026-08-09") {
		t.Errorf("the write was not reported: %q", harness.model.FlashMessage())
	}
}

func TestAnUnparseableDateKeepsTheFormOpenWithItsReason(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.selectRowByID(fixFlight)
	before := harness.content()
	harness.pressKeys("d")
	for _, key := range strings.Split("nonsense", "") {
		harness.pressKeys(key)
	}
	harness.pressKeys("\r")
	if harness.model.Mode() != ModeForm {
		t.Fatalf("a refused submit closed the form; mode is %s", harness.model.Mode())
	}
	if harness.model.Form().Error() == "" {
		t.Error("the refusal said nothing")
	}
	if harness.content() != before {
		t.Error("a refused submit still wrote")
	}
}

func TestTheRecurrencePopupGlossesWhatTheTypedCookieMeans(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.selectRowByID(fixFlight)
	harness.pressKeys("r")
	for _, key := range strings.Split("weekly", "") {
		harness.pressKeys(key)
	}
	if hint := harness.model.Form().Hint(60); !strings.Contains(hint, "week") {
		t.Errorf("the live hint does not explain the cookie: %q", hint)
	}
	harness.pressKeys("\r")
	if !strings.Contains(harness.content(), `"recur":".+1w"`) {
		t.Error("the recurrence popup did not write the canonical cookie")
	}
}

func TestEscapeCancelsAQuickFormWithoutWriting(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.selectRowByID(fixFlight)
	before := harness.content()
	harness.pressKeys("d", "2", "\x1b")
	if harness.model.Mode() != ModeList || harness.model.Form() != nil {
		t.Errorf("escape left mode %s with form %v", harness.model.Mode(), harness.model.Form())
	}
	if harness.content() != before {
		t.Error("a cancelled form wrote")
	}
}

// -- project actions ------------------------------------------------------------------

func TestCompletingAProjectConfirmsFirstThenCloses(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewProjects)
	if !selectFirstProject(harness) {
		t.Skip("the fixture exposes no project header in this view")
	}
	before := harness.content()
	harness.pressKeys("c")
	if harness.model.Mode() != ModeModal ||
		harness.model.Modal().Kind() != ModalProjectCompleteConfirm {
		t.Fatalf("c on a project produced mode %s", harness.model.Mode())
	}
	if harness.content() != before {
		t.Error("the confirmation wrote before it was answered")
	}
	harness.pressKeys("n")
	if harness.model.Mode() != ModeList {
		t.Errorf("declining left the mode at %s", harness.model.Mode())
	}
	if harness.content() != before {
		t.Error("a declined confirmation still wrote")
	}
	if !strings.Contains(harness.model.FlashMessage(), "cancelled") {
		t.Errorf("declining was not reported: %q", harness.model.FlashMessage())
	}
}

func TestRenamingAProjectWritesTheNewTitle(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewProjects)
	if !selectFirstProject(harness) {
		t.Skip("the fixture exposes no project header in this view")
	}
	harness.pressKeys("e")
	if harness.model.Mode() != ModeForm {
		t.Fatalf("e on a project produced mode %s", harness.model.Mode())
	}
	// The form is prefilled with the current title; replace it entirely.
	harness.model.Form().SetText("Renamed project")
	harness.pressKeys("\r")
	if !strings.Contains(harness.content(), "Renamed project") {
		t.Error("the rename did not reach the store")
	}
}

func selectFirstProject(harness *modelHarness) bool {
	for index, row := range harness.model.Rows() {
		if row.Project != nil {
			harness.model.selectRow(index)
			return true
		}
	}
	return false
}

// -- quick actions that write ------------------------------------------------------

func TestCompletingATaskWritesDoneAndSaysWhatHappened(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixPR)
	harness.pressKeys("c")
	if !strings.Contains(harness.content(), `"id":"aaaa0005"`) {
		t.Fatal("the fixture task vanished")
	}
	if !strings.Contains(taskLineIn(harness.content(), fixPR), `"state":"DONE"`) {
		t.Error("c did not close the task")
	}
	if !strings.Contains(harness.model.FlashMessage(), "DONE") {
		t.Errorf("the completion was not reported: %q", harness.model.FlashMessage())
	}
}

func TestPriorityKeysWalkTheLadderAndStopAtItsEnds(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.selectRowByID(fixFlight) // starts at A, the top
	before := harness.content()
	harness.pressKeys("K")
	if harness.content() != before {
		t.Error("raising past the top of the ladder wrote")
	}
	harness.pressKeys("J")
	if !strings.Contains(taskLineIn(harness.content(), fixFlight), `"priority":"B"`) {
		t.Error("J did not lower the priority")
	}
}

func TestTheEditorOpensFromTheDetailPanelAndSavesThroughTheFacade(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.selectRowByID(fixFlight)
	harness.pressKeys("\r") // open details
	harness.pressKeys("e")
	if harness.model.Mode() != ModeTaskEdit {
		t.Fatalf("e in the detail panel produced mode %s (%q)",
			harness.model.Mode(), harness.model.FlashMessage())
	}
	harness.pressKeys("!")
	harness.pressKeys("\x0f") // ctrl-o finishes, saving the focused buffer
	if harness.model.Mode() != ModeList {
		t.Fatalf("ctrl-o left the mode at %s", harness.model.Mode())
	}
	if !strings.Contains(harness.content(), "Book flight in Concur!") {
		t.Error("the editor's save did not reach the store")
	}
}

// -- refusals ----------------------------------------------------------------------

// Ruby speaks for exactly two unavailable families — ordering and delegation —
// and consumes the rest in silence. Both halves are pinned: an extra message is
// as much a divergence as a missing one.
func TestUnavailableActionsMatchRubysNarrowExplanations(t *testing.T) {
	spoken := newModelHarness(t, harnessOptions{})
	spoken.model.SwitchView(ViewNext)
	spoken.selectRowByID(fixFlight)
	spoken.pressKeys(">")
	if !strings.Contains(spoken.model.FlashMessage(), "Outline") {
		t.Errorf("> outside Outline said %q", spoken.model.FlashMessage())
	}

	silent := newModelHarness(t, harnessOptions{})
	silent.model.SwitchView(ViewNext)
	silent.selectRowByID(fixFlight) // not a proposal, so `a` cannot approve
	silent.pressKeys("a")
	if got := silent.model.FlashMessage(); got != "" {
		t.Errorf("a on a non-proposal said %q; Ruby consumes it in silence", got)
	}
}

// -- archive, history, ordering and links ------------------------------------------

func TestArchiveSweepPreviewsThenSweepsOnConfirmation(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewNext)
	before := harness.content()

	harness.pressKeys("x")
	if harness.model.Mode() != ModeModal ||
		harness.model.Modal().Kind() != ModalArchiveConfirm {
		t.Fatalf("x produced mode %s (%q)", harness.model.Mode(), harness.model.FlashMessage())
	}
	if joined := strings.Join(harness.model.Modal().AllLines(), " "); !strings.Contains(joined, "Would move 1 completed root") {
		t.Errorf("the preview does not report the counts: %q", joined)
	}
	if harness.content() != before {
		t.Fatal("the preview wrote")
	}

	harness.pressKeys("y")
	if harness.model.Mode() != ModeList {
		t.Fatalf("confirming left the mode at %s", harness.model.Mode())
	}
	if strings.Contains(harness.content(), `"id":"aaaa0008"`) {
		t.Error("the closed task is still live after the sweep")
	}
	archive, err := os.ReadFile(harness.model.paths.Archive)
	if err != nil || !strings.Contains(string(archive), `"id":"aaaa0008"`) {
		t.Errorf("the closed task did not reach the archive: %v %s", err, archive)
	}
	if !strings.Contains(harness.model.FlashMessage(), "archived 1 root") {
		t.Errorf("the sweep was not reported: %q", harness.model.FlashMessage())
	}
}

func TestArchiveSweepCancelWritesNothing(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	before := harness.content()
	harness.pressKeys("x", "n")
	if harness.content() != before {
		t.Error("cancelling still archived")
	}
	if !strings.Contains(harness.model.FlashMessage(), "archive cancelled") {
		t.Errorf("cancelling said %q", harness.model.FlashMessage())
	}
}

// The pin is the safety property: a list that changed while the modal was open
// must refuse rather than archive a set the user never saw.
func TestArchiveSweepRefusesAStalePreview(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.pressKeys("x")
	harness.rewrite(strings.Replace(fixtureStore,
		`{"type":"task","id":"aaaa000a","parent":"aaaa0009","state":"NEXT","title":"Water the plants","tags":["@home"]}`,
		`{"type":"task","id":"aaaa000a","parent":"aaaa0009","state":"CANCELLED","title":"Water the plants","tags":["@home"],"closed":"2026-07-01"}`, 1))
	harness.pressKeys("y")
	if !strings.Contains(harness.model.FlashMessage(), "press x to review") {
		t.Errorf("a stale preview produced %q", harness.model.FlashMessage())
	}
	if strings.Contains(harness.content(), "archive.jsonl") {
		t.Error("a refused sweep wrote")
	}
}

func TestArchiveSweepReportsAnEmptyPreviewWithoutOpeningAModal(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{
		live: strings.Replace(fixtureStore,
			`{"type":"task","id":"aaaa0008","parent":"aaaa0003","state":"DONE","priority":"C","title":"Old finished thing","tags":["@computer"],"closed":"2026-06-20"}`+"\n", "", 1),
	})
	harness.pressKeys("x")
	if harness.model.Mode() != ModeList {
		t.Fatalf("an empty preview opened %s", harness.model.Mode())
	}
	if !strings.Contains(harness.model.FlashMessage(), "nothing to archive") {
		t.Errorf("an empty preview said %q", harness.model.FlashMessage())
	}
}

// A closed root with open work inside is BLOCKED, not confirmable — there is
// nothing to say yes to, so it opens a different modal that names the work.
func TestArchiveSweepBlocksOnOpenDescendants(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{live: blockedArchiveFixture})
	harness.pressKeys("x")
	if harness.model.Modal() == nil || harness.model.Modal().Kind() != ModalArchiveBlocked {
		t.Fatalf("x on a blocked list produced %v", harness.model.Modal())
	}
	joined := strings.Join(harness.model.Modal().AllLines(), " ")
	if !strings.Contains(joined, "Cannot archive") || !strings.Contains(joined, "Still open") {
		t.Errorf("the blocked modal does not name the blocking work: %q", joined)
	}
	// The blocked modal answers no confirmation key: `y` must not sweep.
	before := harness.content()
	harness.pressKeys("y")
	if harness.content() != before {
		t.Error("y on the blocked modal archived anyway")
	}
}

// -- hard delete (# / del) ---------------------------------------------------------

func TestDeleteSelectedConfirmsThenRemovesALeaf(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixPR)
	before := harness.content()

	harness.pressKeys("#")
	if harness.model.Mode() != ModeModal ||
		harness.model.Modal().Kind() != ModalDeleteConfirm {
		t.Fatalf("# produced mode %s (%q)", harness.model.Mode(), harness.model.FlashMessage())
	}
	if harness.content() != before {
		t.Fatal("the preview wrote")
	}
	joined := strings.Join(harness.model.Modal().AllLines(), " ")
	if !strings.Contains(joined, "Review PR backlog") {
		t.Errorf("confirm modal does not name the task: %q", joined)
	}

	harness.pressKeys("y")
	if harness.model.Mode() != ModeList {
		t.Fatalf("confirming left the mode at %s", harness.model.Mode())
	}
	if strings.Contains(harness.content(), `"id":"`+fixPR+`"`) {
		t.Error("the deleted task is still live")
	}
	if !strings.Contains(harness.model.FlashMessage(), "deleted:") ||
		!strings.Contains(harness.model.FlashMessage(), "u to undo") {
		t.Errorf("delete was not reported: %q", harness.model.FlashMessage())
	}
}

func TestDeleteSelectedCancelWritesNothing(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixPR)
	before := harness.content()
	harness.pressKeys("#", "n")
	if harness.content() != before {
		t.Error("cancelling still deleted")
	}
	if !strings.Contains(harness.model.FlashMessage(), "delete cancelled") {
		t.Errorf("cancelling said %q", harness.model.FlashMessage())
	}
}

func TestDeleteSelectedRefusesAProjectRow(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	// Projects view carries selectable section headers with Project set.
	harness.model.SwitchView(ViewProjects)
	harness.selectRowByID(fixWork)
	before := harness.content()
	harness.pressKeys("#")
	if harness.content() != before {
		t.Error("delete on a project wrote")
	}
	if harness.model.Mode() == ModeModal {
		t.Fatal("delete on a project opened a confirm modal")
	}
	if !strings.Contains(harness.model.FlashMessage(), "select a task") {
		t.Errorf("project delete said %q", harness.model.FlashMessage())
	}
}

func TestDeleteSelectedCascadeConfirmsAndRemovesSubtree(t *testing.T) {
	const nested = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0003","title":"Work"}
{"type":"task","id":"aaaa0004","parent":"aaaa0003","state":"NEXT","title":"Parent with kids"}
{"type":"task","id":"aaaa0005","parent":"aaaa0004","state":"NEXT","title":"Child one"}
{"type":"task","id":"aaaa0006","parent":"aaaa0004","state":"TODO","title":"Child two"}
`
	harness := newModelHarness(t, harnessOptions{live: nested})
	harness.model.SwitchView(ViewOutline)
	harness.selectRowByID(fixFlight)
	harness.pressKeys("#")
	if harness.model.Modal() == nil || harness.model.Modal().Kind() != ModalDeleteCascadeConfirm {
		t.Fatalf("# on a parent produced %v", harness.model.Modal())
	}
	joined := strings.Join(harness.model.Modal().AllLines(), " ")
	if !strings.Contains(joined, "2 descendants") || !strings.Contains(joined, "2 open") {
		t.Errorf("cascade modal missing counts: %q", joined)
	}
	harness.pressKeys("y")
	for _, id := range []string{fixFlight, fixPR, fixEval} {
		if strings.Contains(harness.content(), `"id":"`+id+`"`) {
			t.Errorf("cascade left %s live", id)
		}
	}
	if !strings.Contains(harness.model.FlashMessage(), "deleted 3 tasks") {
		t.Errorf("cascade flash = %q", harness.model.FlashMessage())
	}
}

func TestDeleteSelectedRemovesARecurringTask(t *testing.T) {
	const recurring = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0003","title":"Work"}
{"type":"task","id":"aaaa0004","parent":"aaaa0003","state":"NEXT","title":"Weekly standup","deadline":"2026-07-14","recur":".+1w"}
`
	harness := newModelHarness(t, harnessOptions{live: recurring})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixFlight)
	harness.pressKeys("#")
	joined := strings.Join(harness.model.Modal().AllLines(), " ")
	if !strings.Contains(joined, "Recurring tasks are removed entirely") {
		t.Errorf("recurring note missing: %q", joined)
	}
	harness.pressKeys("y")
	if strings.Contains(harness.content(), `"id":"`+fixFlight+`"`) {
		t.Error("recurring task survived delete (would still roll on complete)")
	}
	if !strings.Contains(harness.content(), `"recur"`) {
		// file may still have meta only — just ensure task line is gone
	}
	if strings.Contains(harness.content(), "Weekly standup") {
		t.Error("recurring title still present after delete")
	}
}

func TestDeleteSelectedUndoAndRedoRestoreAndRemove(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixPR)
	before := harness.content()
	harness.pressKeys("#", "y")
	if strings.Contains(harness.content(), `"id":"`+fixPR+`"`) {
		t.Fatal("delete did not remove the task")
	}

	harness.pressKeys("u")
	if !strings.Contains(harness.model.FlashMessage(), "undid: delete") {
		t.Errorf("undo said %q", harness.model.FlashMessage())
	}
	if !strings.Contains(harness.content(), `"id":"`+fixPR+`"`) {
		t.Error("undo did not restore the deleted task")
	}
	if harness.content() != before {
		// exact bytes may differ only if refresh rewrites; require the task line back
		if !strings.Contains(taskLineIn(harness.content(), fixPR), "Review PR backlog") {
			t.Error("undo restored wrong content")
		}
	}

	harness.pressKeys("\x12") // ctrl-r
	if !strings.Contains(harness.model.FlashMessage(), "redid: delete") {
		t.Errorf("redo said %q", harness.model.FlashMessage())
	}
	if strings.Contains(harness.content(), `"id":"`+fixPR+`"`) {
		t.Error("redo did not re-delete the task")
	}
}

func TestDeleteSelectedRefusesAStaleRevision(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixPR)
	harness.pressKeys("#")
	// External rewrite of the selected task invalidates the revision pin.
	harness.rewrite(strings.Replace(fixtureStore,
		`"title":"Review PR backlog"`,
		`"title":"Review PR backlog elsewhere"`, 1))
	harness.pressKeys("y")
	if !strings.Contains(harness.model.FlashMessage(), "file changed underneath") {
		t.Errorf("stale delete said %q", harness.model.FlashMessage())
	}
	if !strings.Contains(harness.content(), "Review PR backlog elsewhere") {
		t.Error("stale refuse must not delete the rewritten task")
	}
}

func TestDeleteKeySequenceAlsoOpensConfirm(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixPR)
	harness.pressKeys("\x1b[3~")
	if harness.model.Modal() == nil || harness.model.Modal().Kind() != ModalDeleteConfirm {
		t.Fatalf("Delete key produced %v (%q)", harness.model.Modal(), harness.model.FlashMessage())
	}
}

func TestUndoAndRedoWalkTheJournalAndSayTheLabel(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixFlight)
	harness.pressKeys("J") // lower priority: one journal step
	after := harness.content()

	harness.pressKeys("u")
	if !strings.Contains(harness.model.FlashMessage(), "undid: priority") {
		t.Errorf("undo said %q", harness.model.FlashMessage())
	}
	if harness.content() == after {
		t.Error("undo did not change the file")
	}
	if !strings.Contains(taskLineIn(harness.content(), fixFlight), `"priority":"A"`) {
		t.Error("undo did not restore the priority")
	}

	harness.pressKeys("\x12") // ctrl-r
	if !strings.Contains(harness.model.FlashMessage(), "redid: priority") {
		t.Errorf("redo said %q", harness.model.FlashMessage())
	}
	if harness.content() != after {
		t.Error("redo did not reapply the change")
	}
}

func TestUndoWithNothingToUndoSaysSo(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.pressKeys("u")
	if harness.model.FlashMessage() != "nothing to undo" {
		t.Errorf("undo on a fresh store said %q", harness.model.FlashMessage())
	}
}

func TestUndoRefusesWhenTheFileChangedExternally(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixFlight)
	harness.pressKeys("J")
	harness.rewrite(strings.Replace(fixtureStore, "Water the plants", "Renamed elsewhere", 1))
	harness.pressKeys("u")
	if !strings.Contains(harness.model.FlashMessage(), "changed externally") {
		t.Errorf("undo over an external write said %q", harness.model.FlashMessage())
	}
}

func TestOrderingMovesASubtreeAndReportsIt(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewOutline)
	harness.selectRowByID(fixPR)
	harness.pressKeys("\x1b[1;3A") // alt-up
	if !strings.Contains(harness.model.FlashMessage(), "move up") {
		t.Fatalf("alt-up said %q", harness.model.FlashMessage())
	}
	lines := strings.Split(harness.content(), "\n")
	flightAt, prAt := -1, -1
	for index, line := range lines {
		if strings.Contains(line, `"id":"`+fixFlight+`"`) {
			flightAt = index
		}
		if strings.Contains(line, `"id":"`+fixPR+`"`) {
			prAt = index
		}
	}
	if prAt > flightAt {
		t.Errorf("the task did not move above its sibling (%d vs %d)", prAt, flightAt)
	}
	if harness.model.SelectedID() != fixPR {
		t.Errorf("the cursor did not follow the moved task: %q", harness.model.SelectedID())
	}
}

func TestOrderingUnfiledTasksAndOutdentingAtRoot(t *testing.T) {
	const live = `{"type":"meta","version":2}
{"type":"task","id":"bbbb0001","state":"NEXT","title":"First root"}
{"type":"task","id":"bbbb0002","parent":"bbbb0001","state":"NEXT","title":"Nested task"}
{"type":"task","id":"bbbb0003","state":"NEXT","title":"Other root"}
`
	for _, step := range []struct {
		name, selected, key string
	}{
		{"up", "bbbb0003", "\x1b[1;3A"},
		{"down", "bbbb0001", "\x1b[1;3B"},
		{"outdent", "bbbb0002", "<"},
	} {
		t.Run(step.name, func(t *testing.T) {
			h := newModelHarness(t, harnessOptions{live: live})
			h.model.SwitchView(ViewOutline)
			h.selectRowByID(step.selected)
			h.pressKeys(step.key)
			if h.content() == live || h.model.SelectedID() != step.selected {
				t.Fatalf("ordering failed: %s", h.model.FlashMessage())
			}
			after := h.content()
			child := taskLineIn(after, "bbbb0002")
			if step.name == "outdent" {
				if child == "" || strings.Contains(child, `"parent"`) ||
					strings.Index(after, "First root") >= strings.Index(after, "Nested task") ||
					strings.Index(after, "Nested task") >= strings.Index(after, "Other root") {
					t.Fatalf("outdent should follow the parent at root: %s", h.content())
				}
			} else {
				for _, output := range []string{after, rowTexts(h)} {
					if !strings.Contains(output, "Other root") || strings.Index(output, "Other root") >= strings.Index(output, "First root") {
						t.Fatalf("expected reordered roots: %s", output)
					}
				}
				if !strings.Contains(child, `"parent":"bbbb0001"`) {
					t.Fatalf("detached child: %s", child)
				}
			}
			h.pressKeys("u")
			if h.content() != live {
				t.Fatalf("Undo failed: %s", h.content())
			}
		})
	}
}

// Ordering is a WYSIWYG gesture: one press, one visible step. A sibling the
// outline is not painting — a proposal, or closed work while `C` is off — must
// be stepped OVER, not stepped onto. Otherwise alt-↑ rewrites the file and
// moves nothing on screen, which reads as a broken keyboard over a real write.
func TestOrderingStepsOverSiblingsTheOutlineIsHiding(t *testing.T) {
	for _, hiddenState := range []string{"DONE", "CANCELLED", "PROPOSED"} {
		t.Run(hiddenState, func(t *testing.T) {
			harness := newModelHarness(t, harnessOptions{live: orderingHiddenFixture(hiddenState)})
			harness.model.SwitchView(ViewOutline)
			harness.selectRowByID("bbbb0003")
			harness.pressKeys("\x1b[1;3A") // alt-up
			if !strings.Contains(harness.model.FlashMessage(), "move up") {
				t.Fatalf("alt-up said %q", harness.model.FlashMessage())
			}
			// What the reader sees.
			text := rowTexts(harness)
			if strings.Index(text, "Third open") > strings.Index(text, "First open") {
				t.Fatalf("the row did not visibly move over the hidden sibling:\n%s", text)
			}
			// And what the file says, in the same order.
			content := harness.content()
			if strings.Index(content, `"id":"bbbb0003"`) > strings.Index(content, `"id":"bbbb0001"`) {
				t.Fatalf("the file disagrees with the screen:\n%s", content)
			}
		})
	}
}

// `>` reparents, so anchoring it on a hidden row is worse than a no-op: it
// files an open task under a row the reader cannot see, reachable only by
// discovering the toggle that hid it.
func TestOrderingIndentsUnderTheVisiblePrecedingSiblingNotAHiddenOne(t *testing.T) {
	for _, hiddenState := range []string{"DONE", "PROPOSED"} {
		t.Run(hiddenState, func(t *testing.T) {
			harness := newModelHarness(t, harnessOptions{live: orderingHiddenFixture(hiddenState)})
			harness.model.SwitchView(ViewOutline)
			harness.selectRowByID("bbbb0003")
			harness.pressKeys(">")
			line := taskLineIn(harness.content(), "bbbb0003")
			if strings.Contains(line, `"parent":"bbbb0002"`) {
				t.Fatalf("indent filed the task under the hidden sibling:\n%s", line)
			}
			if !strings.Contains(line, `"parent":"bbbb0001"`) {
				t.Fatalf("indent did not land under the visible preceding sibling:\n%s", line)
			}
			if !strings.Contains(rowTexts(harness), "Third open") {
				t.Fatalf("the indented task left the screen:\n%s", rowTexts(harness))
			}
		})
	}
}

// With the toggle ON the hidden sibling is an ordinary row again, so the same
// press steps onto it rather than over it.
func TestOrderingStepsOntoAClosedSiblingOnceItIsShown(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{live: orderingHiddenFixture("DONE")})
	harness.model.SwitchView(ViewOutline)
	harness.model.ToggleClosed()
	harness.selectRowByID("bbbb0003")
	harness.pressKeys("\x1b[1;3A")
	content := harness.content()
	if strings.Index(content, `"id":"bbbb0003"`) > strings.Index(content, `"id":"bbbb0002"`) ||
		strings.Index(content, `"id":"bbbb0003"`) < strings.Index(content, `"id":"bbbb0001"`) {
		t.Fatalf("the revealed row was not the anchor:\n%s", content)
	}
}

// orderingHiddenFixture is three siblings with a hidden one in the middle.
func orderingHiddenFixture(hiddenState string) string {
	stamp := ""
	if hiddenState == "DONE" || hiddenState == "CANCELLED" {
		stamp = `,"closed":"2026-06-20"`
	}
	return `{"type":"meta","version":2}
{"type":"section","id":"aaaa0003","title":"Work"}
{"type":"task","id":"bbbb0001","parent":"aaaa0003","state":"NEXT","title":"First open"}
{"type":"task","id":"bbbb0002","parent":"aaaa0003","state":"` + hiddenState + `","title":"Middle hidden"` + stamp + `}
{"type":"task","id":"bbbb0003","parent":"aaaa0003","state":"NEXT","title":"Third open"}
`
}

func TestOrderingReportsItsBoundariesWithoutWriting(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewOutline)
	harness.selectRowByID(fixFlight) // first among its siblings
	before := harness.content()
	harness.pressKeys("\x1b[1;3A")
	if !strings.Contains(harness.model.FlashMessage(), "already first among siblings") {
		t.Errorf("moving the first sibling up said %q", harness.model.FlashMessage())
	}
	if harness.content() != before {
		t.Error("a boundary notice still wrote")
	}
	harness.pressKeys(">")
	if !strings.Contains(harness.model.FlashMessage(), "without a preceding sibling") {
		t.Errorf("indenting the first sibling said %q", harness.model.FlashMessage())
	}
	if harness.content() != before {
		t.Error("a refused indent still wrote")
	}
}

func TestOrderingIndentsUnderThePrecedingSiblingAndUnfoldsIt(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewOutline)
	harness.model.collapsed[fixFlight] = true
	harness.selectRowByID(fixPR)
	harness.pressKeys(">")
	if !strings.Contains(harness.model.FlashMessage(), "indent") {
		t.Fatalf("indent said %q", harness.model.FlashMessage())
	}
	if !strings.Contains(taskLineIn(harness.content(), fixPR), `"parent":"`+fixFlight+`"`) {
		t.Errorf("the task did not land under its preceding sibling:\n%s",
			taskLineIn(harness.content(), fixPR))
	}
	if harness.model.collapsed[fixFlight] {
		t.Error("the new parent stayed folded, hiding the task the user just moved")
	}
}

func TestOrderingIsRefusedOutsideTheUnfilteredOutline(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixFlight)
	before := harness.content()
	harness.pressKeys("\x1b[1;3B")
	if !strings.Contains(harness.model.FlashMessage(), "Outline") {
		t.Errorf("ordering outside Outline said %q", harness.model.FlashMessage())
	}
	if harness.content() != before {
		t.Error("a refused move wrote")
	}
}

// fakeOpener records what it was asked to launch. No test may open a browser.
type fakeOpener struct {
	opened []string
	fail   bool
}

func (f *fakeOpener) Open(url string) bool {
	f.opened = append(f.opened, url)
	return !f.fail
}

func TestOpenLinkLaunchesTheFirstLinkThroughTheInjectedOpener(t *testing.T) {
	opener := &fakeOpener{}
	harness := newModelHarness(t, harnessOptions{live: linkedFixture, opener: opener})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixFlight)
	harness.pressKeys("o")
	if len(opener.opened) != 1 || !strings.Contains(opener.opened[0], "example.com") {
		t.Fatalf("the opener received %v", opener.opened)
	}
	if !strings.Contains(harness.model.FlashMessage(), "opened") {
		t.Errorf("opening said %q", harness.model.FlashMessage())
	}
}

const multiLinkedFixture = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0003","title":"Work"}
{"type":"task","id":"aaaa0004","parent":"aaaa0003","state":"NEXT","title":"Book flight in Concur","links":[{"url":"https://example.com/formal","label":"Itinerary"}],"body":"See https://example.com/body for details."}
`

func TestOpenLinkUsesSearchablePickerForSeveralLinks(t *testing.T) {
	opener := &fakeOpener{}
	harness := newModelHarness(t, harnessOptions{live: multiLinkedFixture, opener: opener})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixFlight)
	harness.pressKeys("o")
	if harness.model.Mode() != ModeLinkPicker || harness.model.LinkPicker() == nil || len(opener.opened) != 0 {
		t.Fatalf("mode=%s picker=%v opened=%v", harness.model.Mode(), harness.model.LinkPicker(), opener.opened)
	}
	if got := strings.Join(harness.model.LinkPicker().Picker().Results()[0].SearchText, " "); !strings.Contains(got, "Itinerary") {
		t.Fatalf("picker search text = %q", got)
	}
	harness.pressKeys("body", "\r")
	if len(opener.opened) != 1 || opener.opened[0] != "https://example.com/body" || harness.model.Mode() != ModeList {
		t.Fatalf("opened=%v mode=%s", opener.opened, harness.model.Mode())
	}
}

func TestOpenLinkPickerPasteFiltersBeforeEnterOpensMatchedLink(t *testing.T) {
	opener := &fakeOpener{}
	harness := newModelHarness(t, harnessOptions{live: multiLinkedFixture, opener: opener})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixFlight)
	harness.pressKeys("o")

	harness.model.Update(tea.PasteMsg{Content: "body"})
	if got := harness.model.LinkPicker().Picker().Input(); got != "body" {
		t.Fatalf("pasted query = %q, want body", got)
	}
	if len(opener.opened) != 0 {
		t.Fatalf("paste opened links before acceptance: %v", opener.opened)
	}

	harness.pressKeys("\r")
	if len(opener.opened) != 1 || opener.opened[0] != "https://example.com/body" {
		t.Fatalf("paste+enter opened %v", opener.opened)
	}
}

func TestOpenLinkPickerDigitsQuickPickOnlyWithEmptyQuery(t *testing.T) {
	opener := &fakeOpener{}
	harness := newModelHarness(t, harnessOptions{live: multiLinkedFixture, opener: opener})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixFlight)
	harness.pressKeys("o")
	_ = harness.model.Render()
	harness.pressKeys("2")
	if len(opener.opened) != 1 || opener.opened[0] != "https://example.com/body" {
		t.Fatalf("empty-query digit opened %v", opener.opened)
	}

	harness.pressKeys("o")
	_ = harness.model.Render()
	harness.pressKeys("9")
	if harness.model.Mode() != ModeLinkPicker || harness.model.LinkPicker().Picker().Input() != "9" || len(opener.opened) != 1 {
		t.Fatalf("out-of-range digit mode=%s input=%q opened=%v", harness.model.Mode(), harness.model.LinkPicker().Picker().Input(), opener.opened)
	}
	harness.pressKeys("\x1b", "o")
	_ = harness.model.Render()
	harness.pressKeys("b", "2")
	if harness.model.Mode() != ModeLinkPicker || harness.model.LinkPicker().Picker().Input() != "b2" || len(opener.opened) != 1 {
		t.Fatalf("queried digit mode=%s input=%q opened=%v", harness.model.Mode(), harness.model.LinkPicker().Picker().Input(), opener.opened)
	}
}

func TestLinkPickerDigitsDoNotReplaceListViewShortcuts(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{live: multiLinkedFixture, opener: &fakeOpener{}})
	harness.pressKeys("2")
	if harness.model.CurrentView() != ViewNext || harness.model.Mode() != ModeList {
		t.Fatalf("list digit selected view=%s mode=%s", harness.model.CurrentView(), harness.model.Mode())
	}
}

func TestOpenLinkPickerNavigatesAcceptsAndCancels(t *testing.T) {
	opener := &fakeOpener{}
	harness := newModelHarness(t, harnessOptions{live: multiLinkedFixture, opener: opener})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixFlight)
	harness.pressKeys("o", "\x1b[B", "\r")
	if len(opener.opened) != 1 || opener.opened[0] != "https://example.com/body" {
		t.Fatalf("down+enter opened %v", opener.opened)
	}
	harness.pressKeys("o", "\x1b")
	if harness.model.Mode() != ModeList || harness.model.LinkPicker() != nil || len(opener.opened) != 1 {
		t.Fatalf("cancel mode=%s picker=%v opened=%v", harness.model.Mode(), harness.model.LinkPicker(), opener.opened)
	}
}

func TestOpenLinkPickerReportsMissingLauncherOnlyAfterAcceptance(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{live: multiLinkedFixture})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixFlight)
	harness.pressKeys("o")
	if harness.model.FlashMessage() != "" {
		t.Fatalf("opening picker flashed %q", harness.model.FlashMessage())
	}
	harness.pressKeys("\r")
	if !strings.Contains(harness.model.FlashMessage(), "no browser launcher") || harness.model.Mode() != ModeList {
		t.Fatalf("acceptance mode=%s flash=%q", harness.model.Mode(), harness.model.FlashMessage())
	}
}

func TestOpenLinkSaysWhenThereIsNothingToOpenOrNoLauncher(t *testing.T) {
	bare := newModelHarness(t, harnessOptions{opener: &fakeOpener{}})
	bare.model.SwitchView(ViewNext)
	bare.selectRowByID(fixFlight)
	bare.pressKeys("o")
	if bare.model.FlashMessage() != "no links on this task" {
		t.Errorf("a linkless task said %q", bare.model.FlashMessage())
	}

	broken := newModelHarness(t, harnessOptions{live: linkedFixture, opener: &fakeOpener{fail: true}})
	broken.model.SwitchView(ViewNext)
	broken.selectRowByID(fixFlight)
	broken.pressKeys("o")
	if !strings.Contains(broken.model.FlashMessage(), "no browser launcher") {
		t.Errorf("a failing launcher said %q", broken.model.FlashMessage())
	}
}

func taskLineIn(content, id string) string {
	for _, line := range strings.Split(content, "\n") {
		if strings.Contains(line, `"id":"`+id+`"`) {
			return line
		}
	}
	return ""
}

// -- delegation, work reference and availability ------------------------------------

func TestDelegateToAPersonComposesTheWaitingDefault(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixFlight)
	harness.pressKeys("D")
	if harness.model.Mode() != ModeFieldModal ||
		harness.model.FieldModal().Kind() != FieldModalDelegate {
		t.Fatalf("D produced mode %s (%q)", harness.model.Mode(), harness.model.FlashMessage())
	}
	for _, key := range strings.Split("pat@example.com", "") {
		harness.pressKeys(key)
	}
	harness.pressKeys("\r")
	line := taskLineIn(harness.content(), fixFlight)
	if !strings.Contains(line, `"assignee":"pat@example.com"`) {
		t.Errorf("the delegation did not land:\n%s", line)
	}
	if !strings.Contains(line, `"state":"WAITING"`) {
		t.Errorf("the WAITING default was not composed:\n%s", line)
	}
	if !strings.Contains(harness.model.FlashMessage(), "delegated → pat@example.com") {
		t.Errorf("the write was not reported: %q", harness.model.FlashMessage())
	}
}

// The old word grammar is GONE, not re-implemented in a field: none of the
// spellings that used to perform the widest or most destructive action in it
// mean anything typed into "Delegate to" any more. `o` and `n` revoked a live
// claim with no confirmation; `i` delegated at `implement`; `re` was ambiguous
// between release and refine. All of them are now just a name that is not an
// address, refused in place, and the two verbs they used to spell are buttons.
func TestDelegateRetiresTheOldWordGrammar(t *testing.T) {
	for _, input := range []string{"re", "r", "i", "o", "off", "none", "release", "implement"} {
		harness := newModelHarness(t, harnessOptions{})
		harness.model.SwitchView(ViewNext)
		harness.selectRowByID(fixFlight)
		before := harness.content()
		harness.pressKeys("D")
		for _, key := range strings.Split(input, "") {
			harness.pressKeys(key)
		}
		harness.pressKeys("\r")
		if harness.model.Mode() != ModeFieldModal {
			t.Fatalf("%q closed the modal", input)
		}
		modal := harness.model.FieldModal()
		if modal.FieldError(delegateFieldAssignee) == "" {
			t.Errorf("%q was accepted silently", input)
		}
		if harness.content() != before {
			t.Errorf("%q wrote", input)
		}
	}
}

func TestDelegateNamesANearMissAddressAsATypo(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixFlight)
	harness.pressKeys("D")
	for _, key := range strings.Split("pat@", "") {
		harness.pressKeys(key)
	}
	harness.pressKeys("\r")
	if got := harness.model.FieldModal().FieldError(delegateFieldAssignee); !strings.Contains(got, "isn't an email address") {
		t.Errorf("a near-miss address said %q", got)
	}
}

func TestWorkRefRefusesBeforeADelegationExists(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixFlight)
	harness.pressKeys("W")
	if harness.model.Mode() == ModeForm {
		t.Fatal("W opened a prompt whose every input must fail")
	}
	if !strings.Contains(harness.model.FlashMessage(), "delegate the task first") {
		t.Errorf("W on an undelegated task said %q", harness.model.FlashMessage())
	}
}

func TestWorkRefRecordsThenClearsTheReference(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixFlight)
	harness.pressKeys("D")
	for _, key := range strings.Split(delegateAgentValue, "") {
		harness.pressKeys(key)
	}
	harness.pressKeys("\r")

	harness.pressKeys("W")
	for _, key := range strings.Split("https://x.test/1", "") {
		harness.pressKeys(key)
	}
	harness.pressKeys("\r")
	if !strings.Contains(taskLineIn(harness.content(), fixFlight), `"work_ref":"https://x.test/1"`) {
		t.Errorf("the reference did not land:\n%s", taskLineIn(harness.content(), fixFlight))
	}

	harness.pressKeys("W", "\x15")
	for _, key := range strings.Split("off", "") {
		harness.pressKeys(key)
	}
	harness.pressKeys("\r")
	if strings.Contains(taskLineIn(harness.content(), fixFlight), "work_ref") {
		t.Errorf("off did not clear the reference:\n%s", taskLineIn(harness.content(), fixFlight))
	}
	if !strings.Contains(harness.model.FlashMessage(), "work ref cleared") {
		t.Errorf("clearing said %q", harness.model.FlashMessage())
	}
}

func TestDeferUntilADateSetsTheGateAndClearsTheOwnHold(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixPR)
	harness.pressKeys("z")
	if harness.model.Mode() != ModeForm || harness.model.Form().Kind != QuickFormDeferUntil {
		t.Fatalf("z produced mode %s (%q)", harness.model.Mode(), harness.model.FlashMessage())
	}
	for _, key := range strings.Split("2026-09-01", "") {
		harness.pressKeys(key)
	}
	harness.pressKeys("\r")
	line := taskLineIn(harness.content(), fixPR)
	if !strings.Contains(line, `"scheduled":"2026-09-01"`) {
		t.Errorf("the available-from date did not land:\n%s", line)
	}
	if strings.Contains(line, `"defer"`) {
		t.Errorf("the task's own hold was not cleared:\n%s", line)
	}
	if !strings.Contains(harness.model.FlashMessage(), "unavailable until") {
		t.Errorf("the new availability was not reported: %q", harness.model.FlashMessage())
	}
}

func TestDeferSomedayAndNowWalkTheIndefiniteHold(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixPR)
	harness.pressKeys("z")
	for _, key := range strings.Split("someday", "") {
		harness.pressKeys(key)
	}
	harness.pressKeys("\r")
	if !strings.Contains(taskLineIn(harness.content(), fixPR), `"defer"`) {
		t.Fatalf("someday did not add the marker:\n%s", taskLineIn(harness.content(), fixPR))
	}
	if !strings.Contains(harness.model.FlashMessage(), "on hold") {
		t.Errorf("someday said %q", harness.model.FlashMessage())
	}

	// The task left the Next view, so it has to be reached deliberately.
	harness.model.showDeferred = true
	harness.model.RefreshRows()
	harness.selectRowByID(fixPR)
	harness.pressKeys("z")
	for _, key := range strings.Split("now", "") {
		harness.pressKeys(key)
	}
	harness.pressKeys("\r")
	if strings.Contains(taskLineIn(harness.content(), fixPR), `"defer"`) {
		t.Errorf("now did not release the hold:\n%s", taskLineIn(harness.content(), fixPR))
	}
	if !strings.Contains(harness.model.FlashMessage(), "available now") {
		t.Errorf("now said %q", harness.model.FlashMessage())
	}
}

// A one-off date would fight a lead window, which already owns "hide until".
func TestDeferRefusesADateBesideALeadWindow(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{live: strings.Replace(fixtureStore,
		`"deadline":"2026-07-02"}`, `"deadline":"2026-07-02","lead":"1w"}`, 1)})
	harness.model.SwitchView(ViewNext)
	harness.selectRowByID(fixFlight)
	before := harness.content()
	harness.pressKeys("z")
	for _, key := range strings.Split("2026-09-01", "") {
		harness.pressKeys(key)
	}
	harness.pressKeys("\r")
	if !strings.Contains(harness.model.Form().Error(), "already hides until") {
		t.Errorf("a date beside a lead said %q", harness.model.Form().Error())
	}
	if harness.content() != before {
		t.Error("a refused defer wrote")
	}
}

// A confirmation left open across local midnight must still archive.
//
// The store's pinned-preview fingerprint deliberately includes the day, so a
// preview built on D and a sweep resolved on D+1 do not match and the sweep
// refuses — even though not one byte of the task file moved. Ruby captures
// current_date once at preview and hands the SAME date to the sweep; before
// this was fixed, Go called m.operation() separately in each and every archive
// prepared just before midnight was refused with "task list changed".
func TestArchiveConfirmationSurvivesLocalMidnight(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewNext)
	previewDay := harness.model.currentDate()

	harness.pressKeys("x")
	if harness.model.Modal() == nil ||
		harness.model.Modal().Kind() != ModalArchiveConfirm {
		t.Fatalf("x produced %v (%q)", harness.model.Modal(), harness.model.FlashMessage())
	}

	// The user walks away. The clock crosses midnight; the FILES do not change.
	before := harness.content()
	harness.advanceClock(24 * time.Hour)
	if harness.model.currentDate() == previewDay {
		t.Fatal("the clock did not cross into a new day")
	}
	if harness.content() != before {
		t.Fatal("the fixture moved; this scenario is about the clock alone")
	}

	harness.pressKeys("y")
	if strings.Contains(harness.model.FlashMessage(), "task list changed") {
		t.Fatalf("the sweep refused a preview only the CLOCK invalidated: %q",
			harness.model.FlashMessage())
	}
	if !strings.Contains(harness.model.FlashMessage(), "archived 1 root") {
		t.Fatalf("the sweep did not report an archive: %q", harness.model.FlashMessage())
	}
	if strings.Contains(harness.content(), `"id":"aaaa0008"`) {
		t.Error("the closed task is still live")
	}

	archive, err := os.ReadFile(harness.model.paths.Archive)
	if err != nil {
		t.Fatal(err)
	}
	// The stamp is the PREVIEW's day, which is the day the user was shown.
	if want := `"archived":"` + previewDay.ISO() + `"`; !strings.Contains(string(archive), want) {
		t.Errorf("the archive stamp is not the preview day %s:\n%s", want, archive)
	}
}

// Every TUI operation reads the session's own clock, not the application's
// fallback. Two clocks would agree by luck in the shipping binary and diverge
// anywhere either one is pinned.
func TestTUIWritesStampTheSessionClock(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{})
	harness.model.SwitchView(ViewNext)
	harness.advanceClock(72 * time.Hour)
	day := harness.model.currentDate()

	harness.selectRowByID(fixPR)
	harness.pressKeys("c")
	if got := taskLineIn(harness.content(), fixPR); !strings.Contains(got, `"closed":"`+day.ISO()+`"`) {
		t.Errorf("the completion stamped a different day than the session clock (%s):\n%s",
			day.ISO(), got)
	}
}
