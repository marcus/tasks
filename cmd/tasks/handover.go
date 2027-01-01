package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/marcus/tasks/internal/jsonout"
	"github.com/marcus/tasks/internal/store"
)

// The hand-over verbs. The worker holding a task says what it is doing and
// hands its work in; the owner completes the task or sends the work back.

// workerID is the worker a write claims to be: --worker, else TASKS_WORKER_ID.
func workerID(flag string) string {
	if worker := strings.TrimSpace(flag); worker != "" {
		return worker
	}
	return strings.TrimSpace(env.Get("TASKS_WORKER_ID"))
}

// A worker id outlives a claim: the same agent may hold the task again after a
// send back, so what it writes has to say which claim it means.
const claimedAtHint = "missing --claimed-at: pass the delegation.at your claim returned (claim --json, list --delegated --json)"

// progress writes the one line the holding worker says about its work.
func (s *surfaceContext) progress(args []string) int {
	const usage = `usage: tasks progress <ref> "<one line>" --worker <id> --claimed-at <stamp> [--json]`
	worker, rest, _ := extractValue(args, "--worker")
	claimedAt, rest, _ := extractValue(rest, "--claimed-at")
	flags, rest, err := takeFlags(rest, "--json")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) < 2 || strings.TrimSpace(rest[0]) == "" {
		return abort(usage)
	}
	if worker = workerID(worker); worker == "" {
		return abort("missing worker id — " + workerHint)
	}
	if strings.TrimSpace(claimedAt) == "" {
		return abort(claimedAtHint)
	}
	return s.handover(args, rest[0], flags["--json"], store.DelegationRequest{
		Verb: store.VerbProgress, Text: strings.Join(rest[1:], " "), Worker: worker, ClaimedAt: claimedAt,
	}, func(result store.MutationResult) string {
		switch wait := result.Summary.RetryAfter; {
		case wait > 0:
			return fmt.Sprintf("progress not written, the last line is recent (next in %d s): ", wait)
		case !result.Changed():
			return "progress unchanged: "
		}
		return "progress: "
	})
}

// result hands the holding worker's work in.
//
// --file exists for the reason --note-file does: a result is prose, and the
// agent writing one should not have to fight shell quoting.
func (s *surfaceContext) result(args []string) int {
	const usage = `usage: tasks result <ref> "<summary>"|--file <path|-> [--work-ref <url-or-id>] --worker <id> --claimed-at <stamp> [--json]`
	worker, rest, _ := extractValue(args, "--worker")
	claimedAt, rest, _ := extractValue(rest, "--claimed-at")
	workRef, rest, _ := extractValue(rest, "--work-ref")
	file, rest, hasFile := extractValue(rest, "--file")
	flags, rest, err := takeFlags(rest, "--json")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) == 0 || strings.TrimSpace(rest[0]) == "" || hasFile == (len(rest) > 1) {
		return abort(usage)
	}
	if worker = workerID(worker); worker == "" {
		return abort("missing worker id — " + workerHint)
	}
	if strings.TrimSpace(claimedAt) == "" {
		return abort(claimedAtHint)
	}
	for flag, value := range map[string]string{"--work-ref": workRef, "--file": file} {
		if err := refuseFlagAsValue(flag, value); err != nil {
			return abort(err.Error())
		}
	}
	text := strings.Join(rest[1:], " ")
	if hasFile {
		var content []byte
		if file == "-" {
			content, err = io.ReadAll(os.Stdin)
		} else {
			content, err = os.ReadFile(file)
		}
		if err != nil {
			return abort(fmt.Sprintf("cannot read the result: %v", err))
		}
		text = string(content)
	}
	return s.handover(args, rest[0], flags["--json"], store.DelegationRequest{
		Verb: store.VerbResult, Text: normalizeNoteLineEndings(text), WorkRef: clearedWorkRef(strings.TrimSpace(workRef)), Worker: worker, ClaimedAt: claimedAt,
	}, func(store.MutationResult) string { return "result handed in, waiting for review: " })
}

// sendBack returns a waiting result to the agent that handed it in.
func (s *surfaceContext) sendBack(args []string) int {
	note, rest, hasNote, err := noteInput(args)
	if err != nil {
		return abort(err.Error())
	}
	flags, rest, err := takeFlags(rest, "--json")
	if err != nil {
		return abort(err.Error())
	}
	if !hasNote || len(rest) != 1 || strings.TrimSpace(rest[0]) == "" {
		return abort(`usage: tasks send-back <ref> --note "<what to change>"|--note-file <path|-> [--json]`)
	}
	return s.handover(args, rest[0], flags["--json"], store.DelegationRequest{
		Verb: store.VerbSendBack, Text: note,
	}, func(result store.MutationResult) string {
		if item, ok := s.delegationItem(result, result.Summary.TaskID); ok {
			if agent := delegationFields(item.Delegation)["agent"]; agent != "" {
				return "sent back to " + agent + ": "
			}
		}
		return "sent back: "
	})
}

// handover is the half the three share: resolve, write, report.
func (s *surfaceContext) handover(args []string, ref string, asJSON bool,
	request store.DelegationRequest, said func(store.MutationResult) string) int {

	action := string(request.Verb)
	queries, status := s.readQueries(args, action)
	if status != 0 {
		return status
	}
	item, code := resolveRef(queries, ref, refScope{includeDone: true})
	if code != 0 {
		return code
	}
	request.ID = item.ID
	if request.Verb == store.VerbSendBack {
		// The decision is about the result this command found.
		request.ExpectedRevision = queries.Snapshot().RevisionFor(item)
	}
	request.CoalesceKey = s.delegationCoalesceKey(action)
	result := s.writeStore().WriteDelegation(request)
	if status := s.delegationFailed(result, args, action); status != 0 {
		return status
	}
	if asJSON {
		return s.reportTouchedSnapshot(s.delegationSnapshot(result), []string{item.ID}, true,
			func(w *jsonout.Writer) {
				w.KeyBool("written", result.Changed())
				if wait := result.Summary.RetryAfter; wait > 0 {
					w.KeyInt("retry_after_seconds", wait)
				}
			})
	}
	out(said(result) + s.delegationTitle(result, item))
	return 0
}

func init() {
	register("progress", (*surfaceContext).progress)
	register("result", (*surfaceContext).result)
	register("send-back", (*surfaceContext).sendBack)
}
