package journal

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"unicode/utf8"

	"github.com/marcus/tasks/internal/atomic"
)

// RejoinVersion is the format version of rejoin.json.
const RejoinVersion = 1

// RejoinPair names one library pair by the content addresses of its two
// files. A nil archive address means the archive file was absent.
type RejoinPair struct {
	OrgSHA     *string `json:"org_sha"`
	ArchiveSHA *string `json:"archive_sha"`
	Revision   string  `json:"revision"`
}

// Rejoin is the durable recovery record of the latest reviewed rejoin: this
// device's library before the join, the library as downloaded, the joined
// result and the ids the person settled for each side. Only the latest record
// is kept. Its blobs live in the journal's content store and survive history
// pruning while the record references them.
type Rejoin struct {
	ID       string     `json:"id"`
	Created  string     `json:"created"`
	Local    RejoinPair `json:"local"`
	Library  RejoinPair `json:"library"`
	Target   RejoinPair `json:"target"`
	Device   []string   `json:"device"`
	FromLib  []string   `json:"library_chosen"`
	Restored string     `json:"restored,omitempty"`
}

// RecordRejoin interns the three pairs and then replaces rejoin.json
// atomically. The blobs are written first, so a record on disk always names
// content that exists. It reports success; a caller must not touch the task
// files when it fails.
func (j *Journal) RecordRejoin(record Rejoin, local, library, target Snapshot) (Rejoin, bool) {
	if err := ensureDirectory(j.blobsDir()); err != nil {
		return Rejoin{}, false
	}
	for _, pair := range []struct {
		into *RejoinPair
		from Snapshot
	}{{&record.Local, local}, {&record.Library, library}, {&record.Target, target}} {
		state, ok := j.intern(pair.from)
		if !ok {
			return Rejoin{}, false
		}
		pair.into.OrgSHA, pair.into.ArchiveSHA = state.OrgSHA, state.ArchiveSHA
	}
	if !j.writeRejoin(record) {
		return Rejoin{}, false
	}
	return record, true
}

// MarkRejoinRestored notes that Undo installed the record's local pair.
func (j *Journal) MarkRejoinRestored(record Rejoin, at string) bool {
	record.Restored = at
	return j.writeRejoin(record)
}

func (j *Journal) writeRejoin(record Rejoin) bool {
	sort.Strings(record.Device)
	sort.Strings(record.FromLib)
	if record.Device == nil {
		record.Device = []string{}
	}
	if record.FromLib == nil {
		record.FromLib = []string{}
	}
	document := struct {
		Version int    `json:"version"`
		Org     string `json:"org"`
		Rejoin
	}{RejoinVersion, j.org, record}
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if encoder.Encode(document) != nil {
		return false
	}
	discardNonRegular(j.rejoinPath())
	return atomic.Write(j.rejoinPath(), out.String()) == nil
}

// LoadRejoin reads the latest recovery record. Any trouble, including a record
// written for a different task file or one whose blobs are missing or corrupt,
// reads as no record.
func (j *Journal) LoadRejoin() (Rejoin, bool) {
	if !regularFile(j.rejoinPath()) {
		return Rejoin{}, false
	}
	raw, err := os.ReadFile(j.rejoinPath())
	if err != nil || !utf8.Valid(raw) {
		return Rejoin{}, false
	}
	var document struct {
		Version *int    `json:"version"`
		Org     *string `json:"org"`
		Rejoin
	}
	if json.Unmarshal(raw, &document) != nil || document.Version == nil || *document.Version != RejoinVersion ||
		document.Org == nil || *document.Org != j.org || document.ID == "" {
		return Rejoin{}, false
	}
	for _, pair := range document.pairs() {
		if pair.OrgSHA == nil || !validState(State{OrgSHA: pair.OrgSHA, ArchiveSHA: pair.ArchiveSHA}) {
			return Rejoin{}, false
		}
	}
	return document.Rejoin, true
}

// RejoinContent reads one of the record's pairs back, verifying every blob.
func (j *Journal) RejoinContent(pair RejoinPair) (Snapshot, bool) {
	return j.content(State{OrgSHA: pair.OrgSHA, ArchiveSHA: pair.ArchiveSHA})
}

func (r Rejoin) pairs() []RejoinPair { return []RejoinPair{r.Local, r.Library, r.Target} }

// rejoinBlobs are the addresses the current recovery record keeps alive.
func (j *Journal) rejoinBlobs() []string {
	record, ok := j.LoadRejoin()
	if !ok {
		return nil
	}
	var out []string
	for _, pair := range record.pairs() {
		for _, sha := range []*string{pair.OrgSHA, pair.ArchiveSHA} {
			if sha != nil {
				out = append(out, *sha)
			}
		}
	}
	return out
}

func (j *Journal) rejoinPath() string { return filepath.Join(j.dir, "rejoin.json") }
