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
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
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
	var resource struct{ Data struct{ Revision string } }
	if err := json.Unmarshal(old.Body, &resource); err != nil || old.ETag == "" || resource.Data.Revision != old.ETag {
		t.Fatalf("missing or quoted revision: %s, %v", old.Body, err)
	}
	send(`{"method":"PATCH","path":"`+task+`","body":{"title":"No revision"}}`, 428)
	edit := fmt.Sprintf(`{"method":"PATCH","path":"%s","if_match":%q,"body":{"title":"Water & prune 🌱"}}`, task, old.ETag)
	updated := send(edit, 200)
	if updated.ETag == old.ETag || !bytes.Contains(updated.Body, []byte("Water & prune 🌱")) {
		t.Fatalf("edit did not return the new resource: %s", updated.Body)
	}
	stale := send(edit, 412)
	if stale.ETag != updated.ETag || !bytes.Contains(stale.Body, []byte(`"code":"stale_revision"`)) {
		t.Fatalf("lost conflict detail: %s", stale.Body)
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
}
