package record

import "unicode/utf8"

// PlainString is the fast path for the commonest JSON value in a store: a
// string with nothing escaped. When raw is exactly `"..."` whose body holds no
// quote, no backslash, no control byte and only valid UTF-8, the decoded value
// is the body itself and Ruby's generator spells it exactly as raw, so callers
// may skip both the JSON decoder and the re-encoder. Anything else reports
// false and must take the general path.
func PlainString(raw []byte) (string, bool) {
	body, ok := plainStringBody(raw)
	if !ok {
		return "", false
	}
	return string(body), true
}

func plainStringBody(raw []byte) ([]byte, bool) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return nil, false
	}
	body := raw[1 : len(raw)-1]
	ascii := true
	for _, char := range body {
		switch {
		case char == '"' || char == '\\' || char < 0x20:
			return nil, false
		case char >= 0x80:
			ascii = false
		}
	}
	if !ascii && !utf8.Valid(body) {
		return nil, false
	}
	return body, true
}

// IsPlainString reports whether PlainString would accept raw, without
// allocating the decoded value.
func IsPlainString(raw []byte) bool {
	_, ok := plainStringBody(raw)
	return ok
}
