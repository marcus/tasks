package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marcus/tasks/internal/api"
	"github.com/marcus/tasks/internal/application"
	"github.com/marcus/tasks/internal/determinism"
	"github.com/marcus/tasks/internal/journal"
	"github.com/marcus/tasks/internal/store"
	"github.com/marcus/tasks/internal/temporal"
)

// `approve` and `reject` over several refs: one write, one undo step, all or
// nothing. Black-box like every other mutation test — argv in, stdout, stderr
// and exit out, and the file inspected afterwards.

// batchFixture is three flat proposals, a proposal tree (a parent with a
// proposed child and an accepted open child), and one task never proposed.
const batchFixture = `{"type":"meta","version":2}
{"type":"section","id":"ccee0001","title":"Inbox"}
{"type":"task","id":"ccee0002","parent":"ccee0001","state":"PROPOSED","title":"Renew the passport"}
{"type":"task","id":"ccee0003","parent":"ccee0001","state":"PROPOSED","title":"Book the dentist","body":"Seen in the reminder mail."}
{"type":"task","id":"ccee0004","parent":"ccee0001","state":"PROPOSED","title":"Order printer ink"}
{"type":"task","id":"ccee0005","parent":"ccee0001","state":"PROPOSED","title":"Plan the offsite"}
{"type":"task","id":"ccee0006","parent":"ccee0005","state":"PROPOSED","title":"Pick a venue"}
{"type":"task","id":"ccee0007","parent":"ccee0005","state":"INBOX","title":"Ask about dates"}
{"type":"task","id":"ccee0008","parent":"ccee0001","state":"TODO","title":"Accepted work"}
`

func undoLabel(t *testing.T, dir string) any {
	t.Helper()
	return decodeObject(t, runPinned(t, dir, "history", "--json").stdout)["undo"]
}

// The acceptance test from the CLI's side: three approvals are one history
// entry, and one `undo` restores all three to PROPOSED.
func TestApproveSeveralRefsIsOneUndoStep(t *testing.T) {
	dir := seedStore(t, batchFixture)
	before := storeBytes(t, dir)

	// A title fragment, an exact id and a line ref: every ref form resolves.
	result := runPinned(t, dir, "approve", "printer ink", "ccee0002", "L4")
	if result.status != 0 {
		t.Fatalf("approve: exit %d, stderr %q", result.status, result.stderr)
	}
	// One line per proposal, in the order the refs were given, each the line a
	// single approve prints.
	want := "approved → INBOX: Order printer ink\n" +
		"approved → INBOX: Renew the passport\n" +
		"approved → INBOX: Book the dentist\n"
	if result.stdout != want {
		t.Errorf("stdout = %q, want %q", result.stdout, want)
	}
	for _, id := range []string{"ccee0002", "ccee0003", "ccee0004"} {
		if state := recordFor(t, dir, id)["state"]; state != "INBOX" {
			t.Errorf("%s = %v, want INBOX", id, state)
		}
	}
	if label := undoLabel(t, dir); label != "approve 3 proposals" {
		t.Errorf("history label = %v", label)
	}
	after := storeBytes(t, dir)

	if undone := runPinned(t, dir, "undo"); undone.status != 0 {
		t.Fatalf("undo: exit %d, stderr %q", undone.status, undone.stderr)
	}
	if got := storeBytes(t, dir); got != before {
		t.Fatalf("one undo did not restore every proposal:\n%s", got)
	}
	if label := undoLabel(t, dir); label != nil {
		t.Errorf("the batch left a second history entry: %v", label)
	}
	if redone := runPinned(t, dir, "redo"); redone.status != 0 {
		t.Fatalf("redo: exit %d, stderr %q", redone.status, redone.stderr)
	}
	if got := storeBytes(t, dir); got != after {
		t.Error("one redo did not reapply every decision")
	}
}

func TestRejectSeveralRefsRecordsTheNoteOnEach(t *testing.T) {
	dir := seedStore(t, batchFixture)
	result := runPinned(t, dir, "reject", "Book the dentist", "Order printer ink",
		"--note", "Not this quarter.", "--note", "Ask again in spring.")
	if result.status != 0 {
		t.Fatalf("reject: exit %d, stderr %q", result.status, result.stderr)
	}
	want := "rejected → CANCELLED: Book the dentist\nrejected → CANCELLED: Order printer ink\n"
	if result.stdout != want {
		t.Errorf("stdout = %q", result.stdout)
	}
	dentist := recordFor(t, dir, "ccee0003")
	if dentist["state"] != "CANCELLED" || dentist["rejected"] != declineDay || dentist["closed"] != declineDay ||
		dentist["body"] != "Seen in the reminder mail.\nNot this quarter.\nAsk again in spring." {
		t.Errorf("dentist = %v", dentist)
	}
	ink := recordFor(t, dir, "ccee0004")
	if ink["state"] != "CANCELLED" || ink["body"] != "Not this quarter.\nAsk again in spring." {
		t.Errorf("ink = %v", ink)
	}
	if label := undoLabel(t, dir); label != "reject 2 proposals" {
		t.Errorf("history label = %v", label)
	}
	// Both declines are in the review scope, and one undo takes both back out.
	if listed := runPinned(t, dir, "list", "--rejected"); !strings.Contains(listed.stdout, "Book the dentist") ||
		!strings.Contains(listed.stdout, "Order printer ink") {
		t.Errorf("list --rejected = %q", listed.stdout)
	}
	if undone := runPinned(t, dir, "undo"); undone.status != 0 {
		t.Fatalf("undo: exit %d, stderr %q", undone.status, undone.stderr)
	}
	if state := recordFor(t, dir, "ccee0004")["state"]; state != "PROPOSED" {
		t.Errorf("after undo = %v", state)
	}
}

// `--done` over several refs accepts and completes each in the one write. A
// proposal tree may be given in either order: the store decides leaves first.
func TestApproveDoneSeveralRefsCompletesATreeInOneStep(t *testing.T) {
	dir := seedStore(t, batchFixture)
	before := storeBytes(t, dir)

	result := runPinned(t, dir, "approve", "Plan the offsite", "Pick a venue", "--done", "--json")
	if result.status != 0 {
		t.Fatalf("approve --done: exit %d, stderr %q", result.status, result.stderr)
	}
	payload := decodeObject(t, result.stdout)
	touched, _ := payload["touched"].([]any)
	// The two proposals and the accepted child the completion cascaded over,
	// in file order, exactly as a single `approve --done --json` reports.
	titles := []string{}
	for _, entry := range touched {
		task, _ := entry.(map[string]any)
		if task["state"] != "DONE" {
			t.Errorf("touched task = %v", task)
		}
		title, _ := task["title"].(string)
		titles = append(titles, title)
	}
	if strings.Join(titles, "|") != "Plan the offsite|Pick a venue|Ask about dates" {
		t.Errorf("touched = %v", titles)
	}
	if label := undoLabel(t, dir); label != "approve + complete 2 proposals" {
		t.Errorf("history label = %v", label)
	}
	if undone := runPinned(t, dir, "undo"); undone.status != 0 {
		t.Fatalf("undo: exit %d, stderr %q", undone.status, undone.stderr)
	}
	if got := storeBytes(t, dir); got != before {
		t.Error("one undo did not restore the tree and its cascaded child")
	}

	human := runPinned(t, dir, "approve", "Pick a venue", "Plan the offsite", "--done")
	want := "approved + completed → DONE: Pick a venue\napproved + completed → DONE: Plan the offsite\n"
	if human.status != 0 || human.stdout != want {
		t.Errorf("exit %d, stdout %q, stderr %q", human.status, human.stdout, human.stderr)
	}
}

// All or nothing: one ref that cannot be decided refuses every one of them,
// names the ones at fault, and writes nothing.
func TestSeveralRefsAreAllOrNothing(t *testing.T) {
	dir := seedStore(t, batchFixture)
	before := storeBytes(t, dir)

	notProposed := runPinned(t, dir, "approve", "Renew the passport", "Accepted work", "Book the dentist")
	if notProposed.status != 1 || notProposed.stdout != "" {
		t.Fatalf("exit %d, stdout %q", notProposed.status, notProposed.stdout)
	}
	// Each line leads with the task's id, which is what tells two tasks apart.
	want := "ccee0008 Accepted work: task is TODO, not PROPOSED\nno proposal was approved (nothing was written)\n"
	if notProposed.stderr != want {
		t.Errorf("stderr = %q, want %q", notProposed.stderr, want)
	}

	// A parent whose proposed child is left out is the leaves-first refusal.
	incomplete := runPinned(t, dir, "reject", "Renew the passport", "Plan the offsite")
	if incomplete.status != 1 ||
		incomplete.stderr != "ccee0005 Plan the offsite: decide proposed descendants first\n"+
			"no proposal was rejected (nothing was written)\n" {
		t.Errorf("exit %d, stderr %q", incomplete.status, incomplete.stderr)
	}

	// The same task named three times, by three different refs, is reported
	// once.
	repeated := runPinned(t, dir, "approve", "Renew the passport", "ccee0002", "L3", "--done")
	if repeated.status != 1 ||
		repeated.stderr != "ccee0002 Renew the passport: task is listed more than once\n"+
			"no proposal was approved + completed (nothing was written)\n" {
		t.Errorf("exit %d, stderr %q", repeated.status, repeated.stderr)
	}

	// A ref that does not resolve exits 2, as it does alone, before any write.
	missing := runPinned(t, dir, "approve", "Renew the passport", "no such task")
	if missing.status != 2 || !strings.Contains(missing.stderr, "no such task") {
		t.Errorf("exit %d, stderr %q", missing.status, missing.stderr)
	}
	ambiguous := runPinned(t, dir, "approve", "Renew the passport", "the")
	if ambiguous.status != 2 || !strings.Contains(ambiguous.stderr, "ambiguous: the") {
		t.Errorf("exit %d, stderr %q", ambiguous.status, ambiguous.stderr)
	}

	// Every task at fault is named in the one refusal.
	several := runPinned(t, dir, "reject", "Plan the offsite", "Renew the passport", "Accepted work")
	if several.status != 1 ||
		several.stderr != "ccee0005 Plan the offsite: decide proposed descendants first\n"+
			"ccee0008 Accepted work: task is TODO, not PROPOSED\n"+
			"no proposal was rejected (nothing was written)\n" {
		t.Errorf("exit %d, stderr %q", several.status, several.stderr)
	}

	// Under --json the refusal is also one error object on stdout, with the
	// ids at fault as data and the sentence stderr got as its message.
	asJSON := runPinned(t, dir, "approve", "Plan the offsite", "Renew the passport", "Accepted work", "--json")
	if asJSON.status != 1 {
		t.Fatalf("exit %d, stderr %q", asJSON.status, asJSON.stderr)
	}
	document := decodeObject(t, asJSON.stdout)
	if document["error"] != "invalid" || document["action"] != "approve" ||
		document["message"] != strings.TrimSuffix(asJSON.stderr, "\n") {
		t.Errorf("error object = %v", document)
	}
	ids, _ := document["ids"].([]any)
	if len(ids) != 2 || ids[0] != "ccee0005" || ids[1] != "ccee0008" {
		t.Errorf("ids = %v", document["ids"])
	}
	refused, _ := document["items"].([]any)
	if len(refused) != 2 {
		t.Fatalf("items = %v", document["items"])
	}
	parent, _ := refused[0].(map[string]any)
	descendants, _ := parent["proposed_descendant_ids"].([]any)
	if parent["id"] != "ccee0005" || parent["title"] != "Plan the offsite" || parent["error"] != "conflict" ||
		parent["message"] != "decide proposed descendants first" || len(descendants) != 1 || descendants[0] != "ccee0006" {
		t.Errorf("items[0] = %v", parent)
	}
	if accepted, _ := refused[1].(map[string]any); accepted["id"] != "ccee0008" || accepted["error"] != "invalid" ||
		accepted["message"] != "task is TODO, not PROPOSED" {
		t.Errorf("items[1] = %v", refused[1])
	}

	if got := storeBytes(t, dir); got != before {
		t.Fatalf("a refused batch wrote to the store:\n%s", got)
	}
	if label := undoLabel(t, dir); label != nil {
		t.Errorf("a refused batch left a history entry: %v", label)
	}
}

// The flags keep their owners: --note is reject's, --done is approve's, and
// neither verb previews.
func TestSeveralRefsKeepTheSingleRefFlagRules(t *testing.T) {
	dir := seedStore(t, batchFixture)
	before := storeBytes(t, dir)
	for _, test := range []struct {
		argv []string
		want string
	}{
		{[]string{"reject", "Renew the passport", "Book the dentist", "--done"}, "unknown flag: --done"},
		{[]string{"approve", "Renew the passport", "Book the dentist", "--note", "why"}, "unknown flag: --note"},
		{[]string{"approve", "Renew the passport", "Book the dentist", "--dry-run"}, "unknown flag: --dry-run"},
		{[]string{"reject", "Renew the passport", "Book the dentist", "--note"}, "missing value for --note"},
		{[]string{"approve", "Renew the passport", " "}, "usage: tasks approve <ref>... [--done | --delegate <mode>"},
		{[]string{"approve"}, "usage: tasks approve <ref>... [--done | --delegate <mode>"},
		{[]string{"reject"}, `usage: tasks reject <ref>... [--note "reason"] [--json]`},
	} {
		result := runPinned(t, dir, test.argv...)
		if result.status != 1 || !strings.Contains(result.stderr, test.want) {
			t.Errorf("%v: exit %d, stderr %q, want %q", test.argv, result.status, result.stderr, test.want)
		}
	}
	if got := storeBytes(t, dir); got != before {
		t.Fatal("a usage refusal wrote to the store")
	}
}

// A single ref is the command it has always been: the same line, the same
// history label, the same refusals and exit codes.
func TestASingleRefBehavesAsItAlwaysHas(t *testing.T) {
	dir := seedStore(t, batchFixture)

	approved := runPinned(t, dir, "approve", "Renew the passport")
	if approved.status != 0 || approved.stdout != "approved → INBOX: Renew the passport\n" || approved.stderr != "" {
		t.Errorf("approve = %d %q %q", approved.status, approved.stdout, approved.stderr)
	}
	if label := undoLabel(t, dir); label != "approve proposal: Renew the passport" {
		t.Errorf("history label = %v", label)
	}
	rejected := runPinned(t, dir, "reject", "Book the dentist", "--note", "no")
	if rejected.status != 0 || rejected.stdout != "rejected → CANCELLED: Book the dentist\n" {
		t.Errorf("reject = %d %q %q", rejected.status, rejected.stdout, rejected.stderr)
	}
	if label := undoLabel(t, dir); label != "reject proposal: Book the dentist" {
		t.Errorf("history label = %v", label)
	}
	done := runPinned(t, dir, "approve", "Order printer ink", "--done", "--json")
	touched, _ := decodeObject(t, done.stdout)["touched"].([]any)
	if done.status != 0 || len(touched) != 1 {
		t.Errorf("approve --done --json = %d %q", done.status, done.stdout)
	}
	if label := undoLabel(t, dir); label != "approve + complete proposal: Order printer ink" {
		t.Errorf("history label = %v", label)
	}

	before := storeBytes(t, dir)
	notProposed := runPinned(t, dir, "approve", "Accepted work")
	if notProposed.status != 1 || notProposed.stderr != "task is TODO, not PROPOSED\n" {
		t.Errorf("approve of accepted work = %d %q", notProposed.status, notProposed.stderr)
	}
	parent := runPinned(t, dir, "approve", "Plan the offsite")
	if parent.status != 1 || parent.stderr != "decide proposed descendants first\n" {
		t.Errorf("approve of a parent = %d %q", parent.status, parent.stderr)
	}
	if missing := runPinned(t, dir, "approve", "no such task"); missing.status != 2 {
		t.Errorf("approve of a missing ref = %d %q", missing.status, missing.stderr)
	}
	preview := runPinned(t, dir, "approve", "Pick a venue", "--dry-run")
	if preview.status != 1 ||
		preview.stderr != "unknown flag: --dry-run (this command accepts: --json, --done)\n" {
		t.Errorf("approve --dry-run = %d %q", preview.status, preview.stderr)
	}
	if got := storeBytes(t, dir); got != before {
		t.Fatal("a refused single decision wrote to the store")
	}
}

// PARITY. Several refs on the command line and one `POST /proposals/decisions`
// are the same application command, so over the same files, clock and device
// they write the same bytes and leave the same history entry.
func TestSeveralRefsWriteWhatTheHTTPBatchWrites(t *testing.T) {
	const device = "parity"
	now := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
	runCLIAs := func(dir string, argv ...string) cliResult {
		t.Helper()
		previous := env
		env = determinism.Env{
			"TASKS_FILE":      filepath.Join(dir, "tasks.jsonl"),
			"TASKS_ARCHIVE":   filepath.Join(dir, "archive.jsonl"),
			"XDG_STATE_HOME":  filepath.Join(dir, "state"),
			"XDG_CONFIG_HOME": filepath.Join(dir, "cfg"),
			"TASKS_PIN_NOW":   declineDay + "T12:00:00Z",
			"TASKS_DEVICE":    device,
			"TZ":              "UTC",
		}
		defer func() { env = previous }()
		stdout, stderr := captureOutput(t, func() int { return run(argv) })
		return cliResult{stdout: stdout.text, stderr: stderr.text, status: stdout.status}
	}
	// One server over a directory, with the clock, device and journal the CLI
	// above resolves for it.
	httpDecide := func(dir, action string, members map[string]any, ids ...string) {
		t.Helper()
		org, archive := filepath.Join(dir, "tasks.jsonl"), filepath.Join(dir, "archive.jsonl")
		journalDir := journal.DirFor(org, determinism.Env{"XDG_STATE_HOME": filepath.Join(dir, "state")})
		newStore := func() *store.Store {
			return store.NewWriter(org, archive, store.Options{
				JournalDir: journalDir, Device: device, Now: func() time.Time { return now }, MaxDepth: 4,
			})
		}
		context := func() temporal.Context {
			built, err := temporal.NewContext(now, "Etc/UTC", 12)
			if err != nil {
				t.Fatal(err)
			}
			return built
		}
		app, err := application.NewWithStore(newStore, context)
		if err != nil {
			t.Fatal(err)
		}
		server, err := api.New(api.Options{
			App: app, Read: api.NewStoreReader(newStore, context), TemporalContext: context, MaxDepth: 4,
		})
		if err != nil {
			t.Fatal(err)
		}
		call := func(method, path, body string, ifMatch ...string) map[string]any {
			request := httptest.NewRequest(method, path, strings.NewReader(body))
			request.Host = "127.0.0.1:4747"
			for _, revision := range ifMatch {
				request.Header.Set("If-Match", `"`+revision+`"`)
			}
			if body != "" {
				request.Header.Set("Content-Type", "application/json")
			}
			recorder := httptest.NewRecorder()
			server.ServeHTTP(recorder, request)
			if recorder.Code != 200 {
				t.Fatalf("%s %s = %d %s", method, path, recorder.Code, recorder.Body.String())
			}
			return decodeObject(t, recorder.Body.String())
		}
		items := []map[string]any{}
		for _, id := range ids {
			task, _ := call("GET", "/api/v1/tasks/"+id, "")["data"].(map[string]any)
			items = append(items, map[string]any{"id": id, "revision": task["revision"]})
		}
		// The single route: POST /tasks/{id}/approve with the same members as
		// its body, guarded by If-Match.
		if action == "approve-single" {
			encoded, err := json.Marshal(members)
			if err != nil {
				t.Fatal(err)
			}
			revision, _ := items[0]["revision"].(string)
			call("POST", "/api/v1/tasks/"+ids[0]+"/approve", string(encoded), revision)
			return
		}
		body := map[string]any{"action": action, "items": items}
		for name, value := range members {
			body[name] = value
		}
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		call("POST", "/api/v1/proposals/decisions", string(encoded))
	}

	for _, test := range []struct {
		name    string
		argv    []string
		action  string
		members map[string]any
		ids     []string
	}{
		{"approve", []string{"approve", "ccee0004", "ccee0002", "ccee0003"},
			"approve", nil, []string{"ccee0004", "ccee0002", "ccee0003"}},
		{"approve --done", []string{"approve", "ccee0005", "ccee0006", "ccee0002", "--done"},
			"approve", map[string]any{"complete": true}, []string{"ccee0005", "ccee0006", "ccee0002"}},
		{"reject --note", []string{"reject", "ccee0003", "ccee0004", "--note", "Not this quarter.", "--note", "Later."},
			"reject", map[string]any{"notes": []string{"Not this quarter.", "Later."}}, []string{"ccee0003", "ccee0004"}},
		// Approve and delegate: the CLI flags and the `delegate` member are the
		// same command, over a batch with a proposal tree and over one task.
		{"approve --delegate --agent", []string{"approve", "ccee0005", "ccee0006", "ccee0002",
			"--delegate", "research", "--agent", "clara", "--note", "Find the form."},
			"approve", map[string]any{"delegate": map[string]any{"mode": "research", "agent": "clara", "note": "Find the form."}},
			[]string{"ccee0005", "ccee0006", "ccee0002"}},
		{"approve --to --keep-state", []string{"approve", "ccee0003", "ccee0004", "--to", "pat@example.com",
			"--delegate", "refine", "--keep-state"},
			"approve", map[string]any{"delegate": map[string]any{"assignee": "pat@example.com", "mode": "refine", "keep_state": true}},
			[]string{"ccee0003", "ccee0004"}},
		{"approve --agent with no mode", []string{"approve", "ccee0003", "ccee0004", "--agent", "clara"},
			"approve", map[string]any{"delegate": map[string]any{"agent": "clara"}}, []string{"ccee0003", "ccee0004"}},
		{"single approve --delegate", []string{"approve", "ccee0002", "--delegate", "implement"},
			"approve-single", map[string]any{"delegate": map[string]any{"mode": "implement"}}, []string{"ccee0002"}},
		{"single approve --to", []string{"approve", "ccee0003", "--to", "pat@example.com", "--note", "Call first."},
			"approve-single", map[string]any{"delegate": map[string]any{"assignee": "pat@example.com", "note": "Call first."}},
			[]string{"ccee0003"}},
	} {
		viaCLI, viaHTTP := seedStore(t, batchFixture), seedStore(t, batchFixture)
		if result := runCLIAs(viaCLI, test.argv...); result.status != 0 {
			t.Fatalf("%s: exit %d, stderr %q", test.name, result.status, result.stderr)
		}
		httpDecide(viaHTTP, test.action, test.members, test.ids...)

		cliBytes, httpBytes := storeBytes(t, viaCLI), storeBytes(t, viaHTTP)
		if cliBytes != httpBytes {
			t.Errorf("%s: the surfaces wrote different bytes\nCLI:\n%s\nHTTP:\n%s", test.name, cliBytes, httpBytes)
		}
		// The same history entry, read back through the same command.
		cliLabel := decodeObject(t, runCLIAs(viaCLI, "history", "--json").stdout)["undo"]
		httpLabel := decodeObject(t, runCLIAs(viaHTTP, "history", "--json").stdout)["undo"]
		if cliLabel != httpLabel || cliLabel == nil {
			t.Errorf("%s: history labels differ: CLI %v, HTTP %v", test.name, cliLabel, httpLabel)
		}
		// And one CLI undo takes the HTTP batch back, whole.
		if undone := runCLIAs(viaHTTP, "undo"); undone.status != 0 {
			t.Fatalf("%s: undo of the HTTP batch: exit %d, stderr %q", test.name, undone.status, undone.stderr)
		}
		if got, _ := os.ReadFile(filepath.Join(viaHTTP, "tasks.jsonl")); string(got) != batchFixture {
			t.Errorf("%s: one undo did not restore the HTTP batch:\n%s", test.name, got)
		}
	}
}

// Two proposals with one title are told apart by the id each line leads with.
func TestARefusalTellsApartProposalsThatShareATitle(t *testing.T) {
	const twins = `{"type":"meta","version":2}
{"type":"section","id":"ccee0001","title":"Inbox"}
{"type":"task","id":"ccee0021","parent":"ccee0001","state":"PROPOSED","title":"Call the plumber"}
{"type":"task","id":"ccee0022","parent":"ccee0001","state":"TODO","title":"Call the plumber"}
{"type":"task","id":"ccee0023","parent":"ccee0001","state":"PROPOSED","title":"Call the plumber"}
{"type":"task","id":"ccee0024","parent":"ccee0023","state":"PROPOSED","title":"Find the stopcock"}
`
	dir := seedStore(t, twins)
	before := storeBytes(t, dir)
	result := runPinned(t, dir, "approve", "ccee0021", "ccee0022", "ccee0023")
	want := "ccee0022 Call the plumber: task is TODO, not PROPOSED\n" +
		"ccee0023 Call the plumber: decide proposed descendants first\n" +
		"no proposal was approved (nothing was written)\n"
	if result.status != 1 || result.stdout != "" || result.stderr != want {
		t.Errorf("exit %d, stdout %q, stderr %q", result.status, result.stdout, result.stderr)
	}
	if got := storeBytes(t, dir); got != before {
		t.Fatal("a refused batch wrote to the store")
	}
}

// Completing a proposal cascades DONE over the accepted tasks under it, and one
// with follow-ups may not be closed that way. The commit refuses that, after
// every ref has passed its own checks, and the refusal still names the task it
// belongs to and says that nothing was written.
func TestARefusalAtCommitNamesTheTaskAtFault(t *testing.T) {
	const cascade = `{"type":"meta","version":2}
{"type":"section","id":"ccee0001","title":"Inbox"}
{"type":"task","id":"ccee0002","parent":"ccee0001","state":"PROPOSED","title":"Renew the passport"}
{"type":"task","id":"ccee0005","parent":"ccee0001","state":"PROPOSED","title":"Plan the offsite"}
{"type":"task","id":"ccee0007","parent":"ccee0005","state":"INBOX","title":"Ask about dates","flow":{"current_id":"ask","steps":[{"id":"ask","title":"Ask about dates","next":[{"id":"confirm","delay_days":2}],"max_open":0,"checklist":[]},{"id":"confirm","title":"Confirm the dates","next":[],"max_open":0,"checklist":[]}]},"flow_origin":{"flow_id":"ccee0007","step_id":"ask"}}
{"type":"task","id":"ccee0009","parent":"ccee0001","state":"PROPOSED","title":"Tidy the shed"}
`
	dir := seedStore(t, cascade)
	before := storeBytes(t, dir)
	const sentence = "resolve follow-ups or weather holds before closing this task"

	// A single ref refuses with the store's sentence, as it always has.
	single := runPinned(t, dir, "approve", "Plan the offsite", "--done")
	if single.status != 1 || single.stderr != sentence+"\n" {
		t.Fatalf("single ref: exit %d, stderr %q", single.status, single.stderr)
	}

	result := runPinned(t, dir, "approve", "Tidy the shed", "Plan the offsite", "Renew the passport", "--done")
	want := "ccee0005 Plan the offsite: " + sentence + "\n" +
		"no proposal was approved + completed (nothing was written)\n"
	if result.status != 1 || result.stdout != "" || result.stderr != want {
		t.Errorf("exit %d, stdout %q, stderr %q, want %q", result.status, result.stdout, result.stderr, want)
	}
	asJSON := runPinned(t, dir, "approve", "Tidy the shed", "Plan the offsite", "--done", "--json")
	document := decodeObject(t, asJSON.stdout)
	if ids, _ := document["ids"].([]any); asJSON.status != 1 || document["error"] != "invalid" ||
		len(ids) != 1 || ids[0] != "ccee0005" {
		t.Errorf("exit %d, error object %v", asJSON.status, document)
	}
	if got := storeBytes(t, dir); got != before {
		t.Fatal("a batch refused at commit wrote to the store")
	}
	if label := undoLabel(t, dir); label != nil {
		t.Errorf("a batch refused at commit left a history entry: %v", label)
	}

	// Without --done nothing cascades, and the same refs are one step.
	if plain := runPinned(t, dir, "approve", "Tidy the shed", "Plan the offsite", "Renew the passport"); plain.status != 0 {
		t.Fatalf("plain approve: exit %d, stderr %q", plain.status, plain.stderr)
	}
	if label := undoLabel(t, dir); label != "approve 3 proposals" {
		t.Errorf("history label = %v", label)
	}
}

// One command decides at most two hundred proposals. More is a refusal of the
// command as a whole: it names no task, and still says nothing was written.
func TestMoreRefsThanOneBatchTakesAreRefusedWhole(t *testing.T) {
	var fixture strings.Builder
	fixture.WriteString(`{"type":"meta","version":2}` + "\n" + `{"type":"section","id":"ccee0001","title":"Inbox"}` + "\n")
	argv := []string{"approve"}
	for index := 1; index <= store.MaxProposalBatch+1; index++ {
		id := fmt.Sprintf("dd%06x", index)
		fmt.Fprintf(&fixture, `{"type":"task","id":%q,"parent":"ccee0001","state":"PROPOSED","title":"Proposal %d"}`+"\n", id, index)
		argv = append(argv, id)
	}
	dir := seedStore(t, fixture.String())
	before := storeBytes(t, dir)

	tooMany := runPinned(t, dir, argv...)
	want := "a batch decides at most 200 proposals\nno proposal was approved (nothing was written)\n"
	if tooMany.status != 1 || tooMany.stdout != "" || tooMany.stderr != want {
		t.Errorf("exit %d, stdout %q, stderr %q", tooMany.status, tooMany.stdout, tooMany.stderr)
	}
	asJSON := runPinned(t, dir, append(argv, "--json")...)
	document := decodeObject(t, asJSON.stdout)
	if ids, _ := document["ids"].([]any); asJSON.status != 1 || document["error"] != "invalid" ||
		ids == nil || len(ids) != 0 || document["message"] != strings.TrimSuffix(want, "\n") {
		t.Errorf("exit %d, error object %v", asJSON.status, document)
	}
	if got := storeBytes(t, dir); got != before {
		t.Fatal("a refused command wrote to the store")
	}

	// Exactly two hundred is one step.
	full := runPinned(t, dir, argv[:len(argv)-1]...)
	if full.status != 0 {
		t.Fatalf("200 refs: exit %d, stderr %q", full.status, full.stderr)
	}
	if label := undoLabel(t, dir); label != "approve 200 proposals" {
		t.Errorf("history label = %v", label)
	}
}

// A proposal whose accepted subtask repeats by a cookie a newer Tasks wrote
// (ADR 0020) cannot be approved as done: the completion would close the
// repeat. The batch meets the same refusal the single ref does, names the
// proposal it belongs to, and writes nothing.
func TestARefusalOverANewerRepeatNamesTheProposal(t *testing.T) {
	dir := seedStore(t, `{"type":"meta","version":2}
{"type":"section","id":"ccee0001","title":"Inbox"}
{"type":"task","id":"ccee0002","parent":"ccee0001","state":"PROPOSED","title":"Renew the passport"}
{"type":"task","id":"ccee0003","parent":"ccee0001","state":"PROPOSED","title":"Plan the holidays"}
{"type":"task","id":"ccee0004","parent":"ccee0003","state":"INBOX","title":"Send the cards","scheduled":"2026-07-04","recur":"y:07-04@09:00"}
`)
	before := storeBytes(t, dir)
	const sentence = `recur "y:07-04@09:00" on "Send the cards" was written by a newer Tasks; upgrade Tasks to complete it (nothing was written)`

	single := runPinned(t, dir, "approve", "Plan the holidays", "--done")
	if single.status != 1 || single.stderr != sentence+"\n" {
		t.Fatalf("single ref: exit %d, stderr %q", single.status, single.stderr)
	}
	result := runPinned(t, dir, "approve", "Renew the passport", "Plan the holidays", "--done")
	want := "ccee0003 Plan the holidays: " + sentence + "\n" +
		"no proposal was approved + completed (nothing was written)\n"
	if result.status != 1 || result.stdout != "" || result.stderr != want {
		t.Errorf("exit %d, stdout %q, stderr %q, want %q", result.status, result.stdout, result.stderr, want)
	}
	asJSON := runPinned(t, dir, "approve", "Renew the passport", "Plan the holidays", "--done", "--json")
	document := decodeObject(t, asJSON.stdout)
	if ids, _ := document["ids"].([]any); asJSON.status != 1 || document["error"] != "invalid" ||
		len(ids) != 1 || ids[0] != "ccee0003" {
		t.Errorf("exit %d, error object %v", asJSON.status, document)
	}
	if got := storeBytes(t, dir); got != before {
		t.Fatal("a refused batch wrote to the store")
	}
	if label := undoLabel(t, dir); label != nil {
		t.Errorf("a refused batch left a history entry: %v", label)
	}
}
