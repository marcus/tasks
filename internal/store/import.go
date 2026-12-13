package store

import (
	"strconv"
	"strings"

	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/importer"
	"github.com/marcus/tasks/internal/temporal"
)

// ImportRequest is one bulk import, previewed or applied. The caller supplies
// the source bytes both times: the store keeps nothing between the two calls,
// so a preview writes nothing at all, and the token is what proves the apply
// is for the proposal the person saw.
type ImportRequest struct {
	Source   []byte
	Options  importer.Options
	Today    temporal.Date
	Timezone string
	// Apply writes the import. Without it the request is a preview.
	Apply bool
	// Token is the proposal's token, required to apply.
	Token string
	// Selection is what to import. A preview states what applying it would
	// do with every item; the token is the same for any selection.
	Selection importer.Selection
}

// ImportResult is the proposal, and for an applied import what was written.
type ImportResult struct {
	MutationResult
	// Refusal is set when the file itself cannot be imported: too large, too
	// many items, nested too deep, malformed, or bound for a missing section.
	Refusal  *importer.Refusal
	Proposal *importer.Proposal
	Created  []importer.Created
	// Filled is the containers an earlier import brought along that this one
	// filled in. They are changed records, not created ones.
	Filled   []importer.Filled
	Skipped  []importer.Skipped
	Headings []importer.CreatedHeading
}

// readImport reads a source file. It is a variable so a test can hold a read
// open and show that nothing waits on it.
var readImport = importer.Read

// Import previews or applies a bulk import against one checked,
// revision-pinned read of both files.
//
// The file is read before any lock is taken. Reading is the slow part and
// needs nothing from the library, so a large or hostile file never keeps
// another reader or a writer waiting; only placing it against the library,
// and the write, are done under the lock.
//
// A preview takes the shared lock and writes nothing: no id is minted and no
// destination heading is created. An apply takes the exclusive lock, places
// the same source against the library as it is now, and refuses as stale
// unless the token matches, which fails if the source, the options, the
// reader's day or either library file changed since the preview. Everything
// it creates, and every container it fills in, lands in one write and one
// journal step, so one Undo restores both files byte for byte.
func (s *Store) Import(request ImportRequest) ImportResult {
	var result ImportResult
	environment := importer.Environment{Today: request.Today, Timezone: request.Timezone, MaxDepth: s.options.MaxDepth}
	read, unreadable := readImport(request.Source, request.Options, environment)
	lock := s.withSharedLock
	if request.Apply {
		lock = s.withLock
	}
	err := lock(func() error {
		live, err := captureReadSource(s.org, true, true, s.checkOptions())
		if err != nil {
			return err
		}
		archive, err := captureReadSource(s.archive, true, true, s.checkOptions())
		if err != nil {
			return err
		}
		for _, source := range []readSource{live, archive} {
			if _, unsupported := check.UnsupportedVersion(source.records); unsupported {
				result.Status = MutationUnsupportedSchema
				return nil
			}
		}
		// A library with no live file yet is empty, not broken: the first
		// import creates it, exactly as the first capture does.
		if (len(live.raw) > 0 && !live.check.OK()) || !archive.check.OK() {
			result.Status = MutationStoreInvalid
			return nil
		}
		revision := StoreRevisionForContents(live.raw, archive.raw)
		result.StoreRevision = revision
		// Staleness is judged first, as it always was: an apply whose token
		// no longer matches says so whatever else is wrong with the file.
		if request.Apply {
			token := ""
			if read != nil {
				token = read.Token(revision)
			} else {
				token = importer.Token(request.Source, request.Options, environment, revision)
			}
			if request.Token != token {
				result.Status = MutationStale
				return nil
			}
		}
		if unreadable != nil {
			result.refuse(unreadable)
			return nil
		}
		plan, refusal := read.Plan(importer.Library{Live: live.records, Archive: archive.records, Revision: revision}, request.Selection)
		if refusal != nil {
			result.refuse(refusal)
			return nil
		}
		result.Proposal = &plan.Proposal
		result.Status = MutationOK
		if !request.Apply {
			return nil
		}

		taken := map[string]bool{}
		for _, id := range append(idsOf(live.records), idsOf(archive.records)...) {
			taken[id] = true
		}
		build, refusal := plan.Build(request.Selection, live.records, func() string {
			for {
				if id := s.mintID(); !taken[id] {
					taken[id] = true
					return id
				}
			}
		})
		if refusal != nil {
			result.refuse(refusal)
			return nil
		}
		result.Created, result.Filled, result.Skipped, result.Headings = build.Created, build.Filled, build.Skipped, build.Headings
		if len(build.Created) == 0 && len(build.Filled) == 0 {
			result.Status = MutationNoChange
			return nil
		}
		tasks, projects := 0, 0
		for _, created := range build.Created {
			if created.Kind == "project" {
				projects++
			} else {
				tasks++
			}
		}
		parts := []string{}
		if tasks > 0 || len(build.Filled) == 0 {
			parts = append(parts, plural(tasks, "task"))
		}
		if projects > 0 {
			parts = append(parts, plural(projects, "project"))
		}
		if len(build.Filled) > 0 {
			parts = append(parts, strconv.Itoa(len(build.Filled))+" filled in")
		}
		label := "import: " + strings.Join(parts, ", ")
		result.MutationResult = s.commit(s.fileSnapshot(), build.Records,
			label+" from "+importer.FormatLabel(plan.Proposal.Format), "")
		if result.OK() {
			for _, created := range build.Created {
				result.TouchedIDs = append(result.TouchedIDs, created.ID)
			}
			for _, filled := range build.Filled {
				result.TouchedIDs = append(result.TouchedIDs, filled.ID)
			}
		}
		return nil
	})
	if err != nil {
		result.MutationResult = mutationUnavailable(err)
	}
	return result
}

func (r *ImportResult) refuse(refusal *importer.Refusal) {
	r.Refusal = refusal
	r.Proposal = nil
	r.Status = MutationInvalid
	if refusal.Code == importer.RefusalTooDeep {
		r.Status = MutationTooDeep
	}
	r.Errors = []string{refusal.Message}
}

func plural(count int, noun string) string {
	if count == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(count) + " " + noun + "s"
}
