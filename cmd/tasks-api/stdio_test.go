package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Drive the real entry point interactively. The host keeps the port occupied,
// reads each response before sending another request and exits by closing stdin.
func TestStdio(t *testing.T) {
	if port := os.Getenv("TASKS_TEST_STDIO_PORT"); port != "" {
		os.Exit(run([]string{"--stdio", "--port", port}))
	}
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS("../../testdata/fixtures/valid/single-task/store")); err != nil {
		t.Fatal(err)
	}
	socket, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	// The deadline ends a subprocess that hangs. It is not a measure of the
	// work: under the race detector on a busy machine the large import below
	// alone has taken most of fifteen seconds.
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestStdio$")
	cmd.Env = []string{
		"HOME=" + root, "TASKS_DIR=" + root, "XDG_CONFIG_HOME=" + filepath.Join(root, "config"),
		"XDG_STATE_HOME=" + filepath.Join(root, "state"),
		fmt.Sprintf("TASKS_TEST_STDIO_PORT=%d", socket.Addr().(*net.TCPAddr).Port),
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		in.Close()
		if err := cmd.Wait(); err != nil || stderr.Len() != 0 {
			t.Errorf("stdio exit: %v, stderr: %s", err, &stderr)
		}
	}()

	type reply struct {
		Status int
		ETag   string
		Body   json.RawMessage
	}
	reader := bufio.NewReader(out)
	send := func(frame string, status int) reply {
		t.Helper()
		if _, err := fmt.Fprintln(in, frame); err != nil {
			t.Fatal(err)
		}
		line, err := reader.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var r reply
		if err := json.Unmarshal(line, &r); err != nil || r.Status != status || len(r.Body) == 0 {
			t.Fatalf("expected one %d reply, got %s (%v)", status, line, err)
		}
		return r
	}
	for _, bad := range []string{
		"not-json",
		`{"method":"GET","path":"/healthz"}{}`,
		`{"method":"GET","path":"https://example.org"}`,
		`{"method":"GET","path":"/api/v1/%65vents?x=1"}`,
		`{"method":"DELETE","path":"/api/v1/tasks/00000001","unexpected":true}`,
	} {
		send(bad, 400)
	}
	send(strings.Repeat("x", maxFrame)+`{"method":"GET","path":"/healthz"}`, 413)
	send(`{"method":"POST","path":"/api/v1/tasks","body":{"title":"`+strings.Repeat("x", 65536)+`"}}`, 413)
	send(`{"method":"GET","path":"/api/v1/views/outline?include_closed=true"}`, 200)
	meta := send(`{"method":"GET","path":"/api/v1/meta"}`, 200)
	poll := fmt.Sprintf(`{"method":"GET","path":"/api/v1/meta","if_none_match":%q}`, meta.ETag)
	if unchanged := send(poll, 304); string(unchanged.Body) != "null" || unchanged.ETag != meta.ETag {
		t.Fatalf("unexpected conditional reply: %+v", unchanged)
	}

	const task = "/api/v1/tasks/00000001"
	old := send(`{"method":"GET","path":"`+task+`"}`, 200)
	var resource struct {
		Data struct {
			Revision  string
			ParentID  *string `json:"parent_id"`
			SectionID *string `json:"section_id"`
		}
		Meta struct {
			Revision string `json:"store_revision"`
		}
	}
	if err := json.Unmarshal(old.Body, &resource); err != nil || old.ETag == "" || resource.Data.Revision != old.ETag {
		t.Fatalf("missing or quoted revision: %s, %v", old.Body, err)
	}
	// The single-task fixture is a valid unfiled task. A pinned root append
	// must be a no-op, and a stale pin must refuse even with a fresh task ETag.
	if resource.Data.ParentID != nil || resource.Data.SectionID != nil || resource.Meta.Revision == "" {
		t.Fatalf("expected unfiled task with a store revision: %s", old.Body)
	}
	place := func(tag string, status int) reply {
		return send(fmt.Sprintf(`{"method":"PATCH","path":"%s","if_match":%q,"body":{"placement":{"parent_id":"root","before_id":null,"store_revision":%q}}}`, task, tag, resource.Meta.Revision), status)
	}
	if noop := place(old.ETag, 200); !bytes.Contains(noop.Body, []byte(`"changed":false`)) || noop.ETag != old.ETag {
		t.Fatalf("root append changed an unfiled task: %s", noop.Body)
	}
	send(`{"method":"PATCH","path":"`+task+`","body":{"title":"No revision"}}`, 428)
	edit := fmt.Sprintf(`{"method":"PATCH","path":"%s","if_match":%q,"body":{"title":"Water & prune 🌱"}}`, task, old.ETag)
	updated := send(edit, 200)
	if updated.ETag == old.ETag || !bytes.Contains(updated.Body, []byte("Water & prune 🌱")) {
		t.Fatalf("edit did not return the new resource: %s", updated.Body)
	}
	if stalePin := place(updated.ETag, 412); !bytes.Contains(stalePin.Body, []byte(`"code":"stale_revision"`)) {
		t.Fatalf("stale pin: %s", stalePin.Body)
	}
	stale := send(edit, 412)
	if stale.ETag != updated.ETag || !bytes.Contains(stale.Body, []byte(`"code":"stale_revision"`)) {
		t.Fatalf("lost conflict detail: %s", stale.Body)
	}
	// A view's own order (ADR 0019) travels over frames like any write, and a
	// cleared order leaves the task's revision as it was.
	const order = "/api/v1/views/smart:00000000-0000-4000-8000-000000000000/order"
	ordered := send(`{"method":"POST","path":"`+order+`","body":{"task_ids":["00000001"]}}`, 200)
	if !bytes.Contains(ordered.Body, []byte(`"changed":true`)) || !bytes.Contains(ordered.Body, []byte(`"task_ids":["00000001"]`)) {
		t.Fatalf("view order over stdio: %s", ordered.Body)
	}
	if cleared := send(`{"method":"DELETE","path":"`+order+`"}`, 200); !bytes.Contains(cleared.Body, []byte(`"changed":true`)) {
		t.Fatalf("view order clear over stdio: %s", cleared.Body)
	}
	send(poll, 200)
	deleted := send(fmt.Sprintf(`{"method":"DELETE","path":"%s","if_match":%q}`, task, updated.ETag), 204)
	if string(deleted.Body) != "null" {
		t.Fatalf("delete body: %s", deleted.Body)
	}

	projects := send(`{"method":"GET","path":"/api/v1/projects"}`, 200)
	create := func(pin string, status int) reply {
		return send(`{"method":"POST","path":"/api/v1/projects","if_match":`+pin+`,"body":{"title":"Plans"}}`, status)
	}
	for _, missing := range []string{`""`, `"  "`, `null`} {
		create(missing, 422)
	}
	pin := fmt.Sprintf("%q", projects.ETag)
	create(pin, 201)
	if stale := create(pin, 412); !bytes.Contains(stale.Body, []byte(`"code":"stale_revision"`)) {
		t.Fatalf("guarded project write: %s", stale.Body)
	}
	send(`{"method":"POST","path":"/api/v1/projects","body":{"title":"Without a pin"}}`, 201)

	// A batch of proposal decisions is one frame. A frame carries a single
	// `if_match`, so every proposal's revision travels in the body, and the
	// frame is refused if it sends `if_match` as well.
	const decisions = "/api/v1/proposals/decisions"
	propose := func(title string) (string, string) {
		created := send(fmt.Sprintf(`{"method":"POST","path":"/api/v1/tasks","body":{"title":%q,"state":"PROPOSED","project":"Plans"}}`, title), 201)
		var made struct {
			Data struct{ ID, Revision, State string }
		}
		if err := json.Unmarshal(created.Body, &made); err != nil || made.Data.ID == "" || made.Data.State != "PROPOSED" {
			t.Fatalf("propose over stdio: %s (%v)", created.Body, err)
		}
		return made.Data.ID, made.Data.Revision
	}
	firstID, firstRevision := propose("Stdio proposal one")
	secondID, secondRevision := propose("Stdio proposal two")
	batch := func(first string, extra string) string {
		return fmt.Sprintf(`{"method":"POST","path":%q%s,"body":{"action":"approve","items":[{"id":%q,"revision":%q},{"id":%q,"revision":%q}]}}`,
			decisions, extra, firstID, first, secondID, secondRevision)
	}
	send(batch(firstRevision, `,"if_match":"`+firstRevision+`"`), 422)
	if stale := send(batch(old.ETag, ""), 412); !bytes.Contains(stale.Body, []byte(`"code":"stale_revision"`)) ||
		!bytes.Contains(stale.Body, []byte(`"ids":["`+firstID+`"]`)) {
		t.Fatalf("stale batch over stdio: %s", stale.Body)
	}
	var decided struct {
		Data struct{ Tasks []struct{ ID, State string } }
		Meta struct {
			Revision string `json:"store_revision"`
			Changed  bool
		}
	}
	approved := send(batch(firstRevision, ""), 200)
	if err := json.Unmarshal(approved.Body, &decided); err != nil || len(decided.Data.Tasks) != 2 || !decided.Meta.Changed ||
		decided.Data.Tasks[0].ID != firstID || decided.Data.Tasks[0].State != "INBOX" ||
		decided.Data.Tasks[1].ID != secondID || decided.Data.Tasks[1].State != "INBOX" || approved.ETag != decided.Meta.Revision {
		t.Fatalf("batch over stdio: %s (%v)", approved.Body, err)
	}
	// One undo frame takes both approvals back.
	undone := send(fmt.Sprintf(`{"method":"POST","path":"/api/v1/history/undo","body":{"store_revision":%q}}`, decided.Meta.Revision), 200)
	if !bytes.Contains(undone.Body, []byte(`approve 2 proposals`)) {
		t.Fatalf("undo of a batch over stdio: %s", undone.Body)
	}
	for _, id := range []string{firstID, secondID} {
		if again := send(`{"method":"GET","path":"/api/v1/tasks/`+id+`"}`, 200); !bytes.Contains(again.Body, []byte(`"state":"PROPOSED"`)) {
			t.Fatalf("one undo did not restore %s: %s", id, again.Body)
		}
	}

	// Approve and delegate is the same batch frame with a `delegate` member:
	// both proposals land in TODO reserved for clara, with no mode (clara
	// decides how far to go), in one undo step.
	delegated := send(fmt.Sprintf(`{"method":"POST","path":%q,"body":{"action":"approve","delegate":{"agent":"clara"},"items":[{"id":%q,"revision":%q},{"id":%q,"revision":%q}]}}`,
		decisions, firstID, firstRevision, secondID, secondRevision), 200)
	if !bytes.Contains(delegated.Body, []byte(`"state":"TODO"`)) || !bytes.Contains(delegated.Body, []byte(`"agent":"clara"`)) {
		t.Fatalf("approve and delegate over stdio: %s", delegated.Body)
	}
	var after struct {
		Meta struct {
			Revision string `json:"store_revision"`
		}
	}
	_ = json.Unmarshal(delegated.Body, &after)
	if undone := send(fmt.Sprintf(`{"method":"POST","path":"/api/v1/history/undo","body":{"store_revision":%q}}`, after.Meta.Revision), 200); !bytes.Contains(undone.Body, []byte(`approve and delegate 2 proposals`)) {
		t.Fatalf("undo of approve and delegate over stdio: %s", undone.Body)
	}

	// An assistant working its own queue over frames, which is what Daymark's
	// MCP tools sit on: reserve both proposals for clara again, list her queue
	// with the agent filter, claim one (another worker is refused with
	// reserved_for), and release it.
	reserved := send(fmt.Sprintf(`{"method":"POST","path":%q,"body":{"action":"approve","delegate":{"agent":"clara"},"items":[{"id":%q,"revision":%q},{"id":%q,"revision":%q}]}}`,
		decisions, firstID, firstRevision, secondID, secondRevision), 200)
	if !bytes.Contains(reserved.Body, []byte(`"agent":"clara"`)) {
		t.Fatalf("re-delegate over stdio: %s", reserved.Body)
	}
	queue := send(`{"method":"GET","path":"/api/v1/tasks?scope=agent_ready&agent=Clara"}`, 200)
	if !bytes.Contains(queue.Body, []byte(firstID)) || !bytes.Contains(queue.Body, []byte(secondID)) {
		t.Fatalf("clara's queue over stdio: %s", queue.Body)
	}
	if pool := send(`{"method":"GET","path":"/api/v1/tasks?scope=agent_ready&agent=none"}`, 200); bytes.Contains(pool.Body, []byte(firstID)) {
		t.Fatalf("the pool listed a reserved task over stdio: %s", pool.Body)
	}
	current := send(`{"method":"GET","path":"/api/v1/tasks/`+firstID+`"}`, 200)
	wrong := send(fmt.Sprintf(`{"method":"POST","path":"/api/v1/tasks/%s/claim","if_match":%q,"body":{"worker":"wren"}}`, firstID, current.ETag), 409)
	if !bytes.Contains(wrong.Body, []byte(`"reserved_for":"clara"`)) {
		t.Fatalf("reserved claim over stdio: %s", wrong.Body)
	}
	// Daymark mints worker ids as <agent>/<model>/<session>: the first
	// segment is the agent the reservation is checked against.
	if wrongAgent := send(fmt.Sprintf(`{"method":"POST","path":"/api/v1/tasks/%s/claim","if_match":%q,"body":{"worker":"wren/claude-opus-5/s1"}}`, firstID, current.ETag), 409); !bytes.Contains(wrongAgent.Body, []byte(`"reserved_for":"clara"`)) {
		t.Fatalf("another agent's session over stdio: %s", wrongAgent.Body)
	}
	claimed := send(fmt.Sprintf(`{"method":"POST","path":"/api/v1/tasks/%s/claim","if_match":%q,"body":{"worker":"clara/claude-opus-5/s1"}}`, firstID, current.ETag), 200)
	if !bytes.Contains(claimed.Body, []byte(`"status":"claimed"`)) || !bytes.Contains(claimed.Body, []byte(`"assignee":"clara/claude-opus-5/s1"`)) {
		t.Fatalf("claim over stdio: %s", claimed.Body)
	}
	send(fmt.Sprintf(`{"method":"POST","path":"/api/v1/tasks/%s/release","if_match":%q,"body":{"worker":"clara/claude-opus-5/s2"}}`, firstID, claimed.ETag), 409)
	released := send(fmt.Sprintf(`{"method":"POST","path":"/api/v1/tasks/%s/release","if_match":%q,"body":{"worker":"clara/claude-opus-5/s1","note":"Needs Marcus."}}`, firstID, claimed.ETag), 200)
	if !bytes.Contains(released.Body, []byte(`"status":"ready"`)) || !bytes.Contains(released.Body, []byte(`"agent":"clara"`)) {
		t.Fatalf("release over stdio: %s", released.Body)
	}

	// Frames carry the two-step import: a part of a small file, whose parent
	// comes along as a container, and then the whole of it, which fills the
	// container in and says so in both answers. It runs while the library is
	// still small; the large import below is what takes the time.
	nested := func(path string, members map[string]any) string {
		members["source"] = "- Plan the stdio trip @due(2027-03-14)\n  - Pack the stdio bags\n"
		body, _ := json.Marshal(members)
		return fmt.Sprintf(`{"method":"POST","path":%q,"body":%s}`, path, body)
	}
	token := func(answered reply) string {
		var document struct{ Data struct{ Token string } }
		if err := json.Unmarshal(answered.Body, &document); err != nil || document.Data.Token == "" {
			t.Fatalf("no token: %.300s", answered.Body)
		}
		return document.Data.Token
	}
	child := map[string]any{"refs": []string{"2"}}
	part := send(nested("/api/v1/imports/preview", map[string]any{"select": child}), 200)
	if !bytes.Contains(part.Body, []byte(`"will_show_in_inbox":1,"will_show_by_date":0`)) {
		t.Fatalf("the preview does not say where the tasks show: %.900s", part.Body)
	}
	// An item with nothing in it is left out, counted and named once for the
	// file, and the loss beside it carries its code, over these frames as
	// over HTTP.
	empty := send(`{"method":"POST","path":"/api/v1/imports/preview","body":{"source":"{\"format\":\"tasks-import/1\",\"items\":[{\"title\":\"\"},{\"title\":\"Stdio flag\",\"flagged\":true}]}"}}`, 200)
	if !bytes.Contains(empty.Body, []byte(`"untitled_skipped":1`)) || !bytes.Contains(empty.Body, []byte(`"code":"empty_item_skipped","message":"1 item has nothing in it and is not imported: items[0]","value":"1"`)) ||
		!bytes.Contains(empty.Body, []byte(`"code":"flag","field":"flagged"`)) || !bytes.Contains(empty.Body, []byte(`"duplicate_tasks":0,"duplicate_projects":0`)) {
		t.Fatalf("import preview with an empty item: %.1200s", empty.Body)
	}
	// An item that only lacks a title is a task: it is imported as
	// "Untitled", says so on the item, and keeps its date, its notes and
	// what is under it. The fixture is the one the CLI and HTTP tests read.
	reminders, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "import", "untitled.json"))
	if err != nil {
		t.Fatal(err)
	}
	framed, _ := json.Marshal(map[string]any{"method": "POST", "path": "/api/v1/imports/preview", "body": map[string]any{"source": string(reminders)}})
	var untitled struct {
		Data struct {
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
	if err := json.Unmarshal(send(string(framed), 200).Body, &untitled); err != nil {
		t.Fatal(err)
	}
	kept, titles := untitled.Data.Items, []string{}
	for index, item := range kept {
		titles = append(titles, item.Title)
		named := len(item.Warnings) == 1 && item.Warnings[0].Code == "untitled" && item.Warnings[0].Field == "title" &&
			item.Warnings[0].Message == `the source has no title for this item; it is imported as "Untitled"`
		if blank := item.Title == "Untitled"; blank != named || (!blank && len(item.Warnings) != 0) {
			t.Errorf("item %d (%s): warnings %+v", index, item.Title, item.Warnings)
		}
	}
	if got := strings.Join(titles, "|"); got != "Untitled|Untitled|Order the frames|Hang the pictures|Untitled|Water the plants" {
		t.Fatalf("items: %s", got)
	}
	if kept[0].Deadline == nil || kept[0].Deadline.Date != "2027-02-10" || !strings.Contains(kept[4].Notes, "Gate code 4471, ask for Dana") ||
		kept[2].ParentRef == nil || *kept[2].ParentRef != kept[1].Ref || kept[3].ParentRef == nil || *kept[3].ParentRef != kept[1].Ref {
		t.Fatalf("what the untitled items keep: %+v", kept)
	}
	if counts, warnings := untitled.Data.Counts, untitled.Data.Warnings; counts["items"] != 6 || counts["untitled_skipped"] != 1 || counts["will_create"] != 6 || counts["warnings"] != 4 ||
		len(warnings) != 1 || warnings[0].Code != "empty_item_skipped" || warnings[0].Value != "1" || warnings[0].Field != "" ||
		warnings[0].Message != "1 item has nothing in it and is not imported: items[3]" {
		t.Fatalf("counts %v, warnings %+v", counts, warnings)
	}
	if !bytes.Contains(part.Body, []byte(`"outcome":{"action":"carry","reason":"not_selected"`)) || !bytes.Contains(part.Body, []byte(`"detached":false,"state":"INBOX","dated":false}`)) {
		t.Fatalf("import preview of a part: %.900s", part.Body)
	}
	send(nested("/api/v1/imports", map[string]any{"select": child, "token": token(part)}), 200)
	whole := send(nested("/api/v1/imports/preview", map[string]any{}), 200)
	if !bytes.Contains(whole.Body, []byte(`"sets":["state","deadline"],"kept":[]}`)) ||
		!bytes.Contains(whole.Body, []byte(`"outcome":{"action":"fill","reason":null,"under":null,"detached":false,"state":"TODO","dated":true}`)) ||
		!bytes.Contains(whole.Body, []byte(`"will_fill":1`)) {
		t.Fatalf("import preview of the whole after a part: %.1200s", whole.Body)
	}
	if filled := send(nested("/api/v1/imports", map[string]any{"token": token(whole)}), 200); !bytes.Contains(filled.Body, []byte(`"kind":"task","sets":["state","deadline"],"kept":[]}]`)) ||
		!bytes.Contains(filled.Body, []byte(`"filled":1`)) || !bytes.Contains(filled.Body, []byte(`"changed":true`)) {
		t.Fatalf("import apply that fills a container: %.600s", filled.Body)
	}
	// An import frame carries a whole source file, so it alone may exceed the
	// ordinary line limit. The same frames preview, apply and find the
	// duplicates on a second look. The file opens with the same title
	// twice; those are two tasks, not one and its copy.
	source := strings.Repeat("- [ ] A task with a reasonably long title to fill the line\n", 2)
	for index := 0; len(source) < maxFrame+maxFrame/2; index++ {
		source += fmt.Sprintf("- [ ] Imported task number %d\n    %s\n", index, strings.Repeat("A line of notes. ", 60))
	}
	importFrame := func(path string, members map[string]any) string {
		members["source"] = source
		body, err := json.Marshal(members)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf(`{"method":"POST","path":%q,"body":%s}`, path, body)
	}
	var proposal struct {
		Data struct {
			Token  string
			Counts struct {
				Items      int
				Duplicates int
				WillCreate int `json:"will_create"`
			}
		}
		Meta struct {
			Revision string `json:"store_revision"`
		}
	}
	preview := send(importFrame("/api/v1/imports/preview", map[string]any{}), 200)
	if err := json.Unmarshal(preview.Body, &proposal); err != nil || proposal.Data.Token == "" || proposal.Data.Counts.Items < 1000 ||
		proposal.Data.Counts.Duplicates != 0 || preview.ETag != proposal.Meta.Revision {
		t.Fatalf("import preview: %.300s (%v)", preview.Body, err)
	}
	wanted := proposal.Data.Counts.WillCreate
	// A selection is previewed over the same frames, and the answer states
	// the selection and what it does with every item.
	chosen := send(importFrame("/api/v1/imports/preview", map[string]any{"select": map[string]any{"refs": []string{"1"}, "ancestors": "flat"}}), 200)
	if !bytes.Contains(chosen.Body, []byte(`"selection":{"refs":["1"],"duplicates":"skip","completed":"include","ancestors":"flat"}`)) ||
		!bytes.Contains(chosen.Body, []byte(`"outcome":{"action":"skip","reason":"not_selected","under":null,"detached":false,"state":null,"dated":false}`)) ||
		!bytes.Contains(chosen.Body, []byte(`"token":"`+proposal.Data.Token+`"`)) {
		t.Fatalf("import preview of a selection: %.600s", chosen.Body)
	}
	if unchanged := send(`{"method":"GET","path":"/api/v1/meta"}`, 200); !bytes.Contains(unchanged.Body, []byte(proposal.Meta.Revision)) {
		t.Fatal("an import preview changed the library")
	}
	applied := send(importFrame("/api/v1/imports", map[string]any{"token": proposal.Data.Token}), 200)
	if !bytes.Contains(applied.Body, []byte(fmt.Sprintf(`"created":%d`, wanted))) || !bytes.Contains(applied.Body, []byte(`"changed":true`)) || applied.ETag == preview.ETag {
		t.Fatalf("import apply: %.300s", applied.Body)
	}
	if stale := send(importFrame("/api/v1/imports", map[string]any{"token": proposal.Data.Token}), 412); !bytes.Contains(stale.Body, []byte(`"code":"stale_revision"`)) {
		t.Fatalf("stale import: %s", stale.Body)
	}
	again := send(importFrame("/api/v1/imports/preview", map[string]any{}), 200)
	if err := json.Unmarshal(again.Body, &proposal); err != nil || proposal.Data.Counts.WillCreate != 0 {
		t.Fatalf("second import preview: %.300s", again.Body)
	}
	// A frame that size on any other path is still refused.
	send(`{"method":"POST","path":"/api/v1/tasks","body":{"title":"`+strings.Repeat("x", maxFrame)+`"}}`, 413)
}
