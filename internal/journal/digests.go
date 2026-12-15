package journal

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"unicode/utf8"
)

// blobDigests remembers the SHA-256 of the last few blob contents this
// process hashed. Every edit interns the unchanged archive again, and every
// history read verifies the same blobs again; comparing megabytes is several
// times cheaper than hashing them. Content is the key: a remembered digest is
// used only for bytes equal to the text it was computed from, and a blob is
// accepted only if its bytes equal remembered text that hashed to its name
// and was valid UTF-8 (the checks read makes).
var blobDigests digestMemo

const digestMemoEntries = 4

type digestMemo struct {
	sync.Mutex
	entries []digestEntry // most recent first
}

type digestEntry struct {
	text, sha string
	// utf8 is whether text is valid UTF-8: 0 unknown, 1 yes, 2 no.
	utf8 int8
}

// digest is the hex SHA-256 of text.
func (m *digestMemo) digest(text string) string {
	m.Lock()
	for _, entry := range m.entries {
		if len(entry.text) == len(text) && entry.text == text {
			m.Unlock()
			return entry.sha
		}
	}
	m.Unlock()
	sum := sha256.Sum256([]byte(text))
	sha := hex.EncodeToString(sum[:])
	m.remember(text, sha, 0)
	return sha
}

// verified reports whether raw is exactly remembered text whose digest is sha,
// returning that text.
func (m *digestMemo) verified(sha string, raw []byte) (string, bool) {
	m.Lock()
	defer m.Unlock()
	for index := range m.entries {
		entry := &m.entries[index]
		if entry.sha != sha || len(entry.text) != len(raw) || entry.text != string(raw) {
			continue
		}
		if entry.utf8 == 0 {
			entry.utf8 = 2
			if utf8.ValidString(entry.text) {
				entry.utf8 = 1
			}
		}
		return entry.text, entry.utf8 == 1
	}
	return "", false
}

func (m *digestMemo) remember(text, sha string, valid int8) {
	m.Lock()
	defer m.Unlock()
	kept := []digestEntry{{text: text, sha: sha, utf8: valid}}
	for _, entry := range m.entries {
		if entry.sha != sha && len(kept) < digestMemoEntries {
			kept = append(kept, entry)
		}
	}
	m.entries = kept
}
