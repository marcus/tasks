package main

import (
	"strings"
	"testing"
)

// tasks GH #41 through the real entry point: a list a newer Tasks wrote checks
// clean (with a warning), takes writes elsewhere, and a refused write says
// which side to upgrade instead of "task file is already invalid".
func TestNewerValueThroughTheCLI(t *testing.T) {
	dir := seedStore(t, `{"type":"meta","version":2}
{"type":"section","id":"aa000001","title":"Inbox"}
{"type":"task","id":"aa000010","parent":"aa000001","state":"TODO","title":"Send the cards","scheduled":"2026-07-04","recur":"y:07-04@09:00"}
{"type":"task","id":"aa000012","parent":"aa000001","state":"TODO","title":"Unrelated"}
`)
	check := runCLI(t, dir, "check")
	if check.status != 0 || !strings.Contains(check.stdout+check.stderr, "written by a newer Tasks") {
		t.Fatalf("check = %d\n%s%s", check.status, check.stdout, check.stderr)
	}
	if capture := runCLI(t, dir, "capture", "Anything"); capture.status != 0 {
		t.Fatalf("capture = %d %s", capture.status, capture.stderr)
	}
	if done := runCLI(t, dir, "done", "Unrelated"); done.status != 0 {
		t.Fatalf("done on an unrelated task = %d %s", done.status, done.stderr)
	}
	before := storeBytes(t, dir)
	refused := runCLI(t, dir, "done", "Send the cards")
	if refused.status == 0 || !strings.Contains(refused.stderr, "upgrade Tasks to complete this task") ||
		strings.Contains(refused.stderr, "already invalid") {
		t.Fatalf("done on the newer repeat = %d %q", refused.status, refused.stderr)
	}
	if storeBytes(t, dir) != before {
		t.Error("a refused done changed the file")
	}
	show := runCLI(t, dir, "show", "Send the cards")
	if !strings.Contains(show.stdout, "written by a newer Tasks; does not repeat here") {
		t.Errorf("show does not say the repeat is newer:\n%s", show.stdout)
	}
}
