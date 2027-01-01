package main

import (
	"encoding/json"
	"net/http/httptest"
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

// The three operations an assistant needs to work its own queue, which
// Daymark's MCP tools are built on: list what is reserved for it (and the
// unreserved pool), claim, and release; then the hand-over: report, hand in,
// send back. The CLI and the API agree on each:
// the same tasks in the same order, and the same bytes and history entry
// after a claim or a release.
const agentQueueFixture = `{"type":"meta","version":2}
{"type":"section","id":"ccee0001","title":"Inbox"}
{"type":"task","id":"ccee0011","parent":"ccee0001","state":"TODO","priority":"B","title":"Clara research","delegation":{"kind":"agent","mode":"research","status":"ready","at":"2026-07-19T10:00:00Z","agent":"clara"}}
{"type":"task","id":"ccee0012","parent":"ccee0001","state":"TODO","priority":"A","title":"Clara decides","delegation":{"kind":"agent","mode":"open","status":"ready","at":"2026-07-19T11:00:00Z","agent":"Clara"}}
{"type":"task","id":"ccee0013","parent":"ccee0001","state":"TODO","title":"Pool work","delegation":{"kind":"agent","mode":"implement","status":"ready","at":"2026-07-19T12:00:00Z"}}
{"type":"task","id":"ccee0014","parent":"ccee0001","state":"TODO","title":"For wren","delegation":{"kind":"agent","mode":"refine","status":"ready","at":"2026-07-19T13:00:00Z","agent":"wren"}}
`

func TestAgentQueueListClaimReleaseParity(t *testing.T) {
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
	type reply struct {
		code int
		body map[string]any
	}
	serve := func(dir string) func(method, path, body string, ifMatch string) reply {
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
		return func(method, path, body, ifMatch string) reply {
			request := httptest.NewRequest(method, path, strings.NewReader(body))
			request.Host = "127.0.0.1:4747"
			if body != "" {
				request.Header.Set("Content-Type", "application/json")
			}
			if ifMatch != "" {
				request.Header.Set("If-Match", ifMatch)
			}
			recorder := httptest.NewRecorder()
			server.ServeHTTP(recorder, request)
			return reply{recorder.Code, decodeObject(t, recorder.Body.String())}
		}
	}
	cliIDs := func(text string) []string {
		var rows []map[string]any
		if err := json.Unmarshal([]byte(text), &rows); err != nil {
			t.Fatalf("list --json: %v\n%s", err, text)
		}
		ids := []string{}
		for _, row := range rows {
			ids = append(ids, row["id"].(string))
		}
		return ids
	}
	apiIDs := func(answer reply) []string {
		rows, _ := answer.body["data"].([]any)
		ids := []string{}
		for _, row := range rows {
			ids = append(ids, row.(map[string]any)["id"].(string))
		}
		return ids
	}

	dir := seedStore(t, agentQueueFixture)
	call := serve(dir)
	for filter, want := range map[string]string{
		"clara": "ccee0012,ccee0011", "CLARA": "ccee0012,ccee0011", "none": "ccee0013",
		"any": "ccee0012,ccee0011,ccee0013,ccee0014",
	} {
		viaCLI := runCLIAs(dir, "list", "--agent-ready", "--agent", filter, "--json")
		viaAPI := call("GET", "/api/v1/tasks?scope=agent_ready&agent="+filter, "", "")
		if viaCLI.status != 0 || viaAPI.code != 200 {
			t.Fatalf("%s: CLI %d %q, API %d", filter, viaCLI.status, viaCLI.stderr, viaAPI.code)
		}
		cli, http := strings.Join(cliIDs(viaCLI.stdout), ","), strings.Join(apiIDs(viaAPI), ",")
		if cli != want || http != want {
			t.Errorf("agent=%s: CLI %s, API %s, want %s", filter, cli, http, want)
		}
	}

	// Claim, then release, on two copies: one through each surface.
	viaCLI, viaHTTP := seedStore(t, agentQueueFixture), seedStore(t, agentQueueFixture)
	httpCall := serve(viaHTTP)
	etag := func(id string) string {
		return `"` + httpCall("GET", "/api/v1/tasks/"+id, "", "").body["data"].(map[string]any)["revision"].(string) + `"`
	}
	refused := httpCall("POST", "/api/v1/tasks/ccee0012/claim", `{"worker":"wren"}`, etag("ccee0012"))
	cliRefused := runCLIAs(viaCLI, "claim", "ccee0012", "--worker", "wren", "--json")
	details, _ := refused.body["error"].(map[string]any)["details"].(map[string]any)
	if refused.code != 409 || details["reserved_for"] != "Clara" || cliRefused.status != 1 ||
		!strings.Contains(cliRefused.stdout, `"reserved_for":"Clara"`) {
		t.Fatalf("reserved claim: API %d %v, CLI %d %q", refused.code, refused.body, cliRefused.status, cliRefused.stdout)
	}
	for _, step := range []struct {
		argv   []string
		method string
		path   string
		body   string
	}{
		{[]string{"claim", "ccee0012", "--worker", "clara"}, "POST", "/api/v1/tasks/ccee0012/claim", `{"worker":"clara"}`},
		{[]string{"release", "ccee0012", "--worker", "clara", "--note", "Needs Marcus."}, "POST", "/api/v1/tasks/ccee0012/release",
			`{"worker":"clara","note":"Needs Marcus."}`},
		{[]string{"claim", "ccee0013", "--worker", "clara"}, "POST", "/api/v1/tasks/ccee0013/claim", `{"worker":"clara"}`},
		{[]string{"progress", "ccee0013", "Reading the brief", "--worker", "clara"}, "PUT", "/api/v1/tasks/ccee0013/progress",
			`{"text":"Reading the brief","worker":"clara"}`},
		{[]string{"result", "ccee0013", "Done.", "--work-ref", "pr/7", "--worker", "clara"}, "PUT", "/api/v1/tasks/ccee0013/result",
			`{"summary":"Done.","work_ref":"pr/7","worker":"clara"}`},
		{[]string{"send-back", "ccee0013", "--note", "Add a test."}, "POST", "/api/v1/tasks/ccee0013/send_back", `{"note":"Add a test."}`},
		{[]string{"claim", "ccee0013", "--worker", "clara"}, "POST", "/api/v1/tasks/ccee0013/claim", `{"worker":"clara"}`},
		{[]string{"result", "ccee0013", "Tested.", "--worker", "clara"}, "PUT", "/api/v1/tasks/ccee0013/result",
			`{"summary":"Tested.","worker":"clara"}`},
		{[]string{"undelegate", "ccee0013"}, "POST", "/api/v1/tasks/ccee0013/undelegate", ""},
	} {
		id := strings.Split(step.path, "/")[4]
		if verb := step.argv[0]; verb == "progress" || verb == "result" {
			// Both name the claim they belong to, as the claim returned it.
			marker := httpCall("GET", "/api/v1/tasks/"+id, "", "").body["data"].(map[string]any)["delegation"].(map[string]any)
			at := marker["at"].(string)
			step.argv = append(step.argv, "--claimed-at", at)
			step.body = strings.TrimSuffix(step.body, "}") + `,"claimed_at":"` + at + `"}`
		}
		if result := runCLIAs(viaCLI, step.argv...); result.status != 0 {
			t.Fatalf("%v: exit %d %q", step.argv, result.status, result.stderr)
		}
		if answer := httpCall(step.method, step.path, step.body, etag(id)); answer.code != 200 {
			t.Fatalf("%s %s: %d %v", step.method, step.path, answer.code, answer.body)
		}
		if storeBytes(t, viaCLI) != storeBytes(t, viaHTTP) {
			t.Fatalf("%v: the surfaces wrote different bytes\nCLI:\n%s\nHTTP:\n%s", step.argv, storeBytes(t, viaCLI), storeBytes(t, viaHTTP))
		}
		cliLabel := decodeObject(t, runCLIAs(viaCLI, "history", "--json").stdout)["undo"]
		httpLabel := decodeObject(t, runCLIAs(viaHTTP, "history", "--json").stdout)["undo"]
		if cliLabel != httpLabel || cliLabel == nil {
			t.Errorf("%v: history labels differ: CLI %v, HTTP %v", step.argv, cliLabel, httpLabel)
		}
	}
}
