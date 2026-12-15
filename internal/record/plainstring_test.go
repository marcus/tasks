package record

import (
	"bytes"
	"encoding/json"
	"testing"
)

// Every value PlainString accepts must decode to the same string through the
// JSON decoder and re-encode to the same bytes through the general encoder.
func TestPlainStringAgreesWithDecoderAndEncoder(t *testing.T) {
	cases := []string{
		`""`, `"a"`, `"Open task 1 2"`, `"naïve résumé 日本語 🌱"`, `"<&>"`, "\" \"",
		`"a\"b"`, `"a\\b"`, `"a\nb"`, "\"a\tb\"", `"é"`, `"x`, `x"`, `"`, `null`, `1`,
		` "a"`, `"a" `, "\"\xff\"", "\"\xe2\x82\"", "\"a\x7fb\"",
	}
	for _, raw := range cases {
		value, plain := PlainString([]byte(raw))
		var decoded string
		decodeErr := json.Unmarshal([]byte(raw), &decoded)
		if plain {
			if decodeErr != nil || decoded != value {
				t.Errorf("%q: plain %q, decoder %q (%v)", raw, value, decoded, decodeErr)
			}
			var general bytes.Buffer
			encodeString(&general, decoded)
			if general.String() != raw {
				t.Errorf("%q: general encoder spells %q", raw, general.String())
			}
		}
	}
	for raw, want := range map[string]bool{`"a"`: true, `"a\"b"`: false, "\"\xff\"": false, ` "a"`: false, "\"a\nb\"": false} {
		if _, plain := PlainString([]byte(raw)); plain != want {
			t.Errorf("%q: plain = %v, want %v", raw, plain, want)
		}
	}
}
