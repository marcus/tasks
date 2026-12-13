package store

import (
	"strconv"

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
	Token     string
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
	Skipped  []importer.Skipped
	Headings []importer.CreatedHeading
}

// Import previews or applies a bulk import against one checked,
// revision-pinned read of both files.
//
// A preview takes the shared lock and writes nothing: no id is minted and no
// destination heading is created. An apply takes the exclusive lock, makes
// the same plan again from the same bytes, and refuses as stale unless the
// plan's token matches — which fails if the source, the options, the reader's
// day or either library file changed since the preview. Everything it creates
// lands in one write and one journal step, so one Undo restores both files
// byte for byte.
func (s *Store) Import(request ImportRequest) ImportResult {
	var result ImportResult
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
		environment := importer.Environment{Today: request.Today, Timezone: request.Timezone, MaxDepth: s.options.MaxDepth}
		if request.Apply && request.Token != importer.Token(request.Source, request.Options, environment, revision) {
			result.Status = MutationStale
			return nil
		}
		plan, refusal := importer.Preview(request.Source, request.Options, environment,
			importer.Library{Live: live.records, Archive: archive.records, Revision: revision})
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
		result.Created, result.Skipped, result.Headings = build.Created, build.Skipped, build.Headings
		if len(build.Created) == 0 {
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
		label := "import: " + plural(tasks, "task")
		if projects > 0 {
			label += ", " + plural(projects, "project")
		}
		result.MutationResult = s.commit(s.fileSnapshot(), build.Records,
			label+" from "+importer.FormatLabel(plan.Proposal.Format), "")
		if result.OK() {
			for _, created := range build.Created {
				result.TouchedIDs = append(result.TouchedIDs, created.ID)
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
