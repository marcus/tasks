package temporal

import "testing"

func TestIsStoredDateShapeMatchesPattern(t *testing.T) {
	for _, value := range []string{"", "2026-01-02", "2026-1-02", "2026-01-2", "20260-01-02", "2026/01/02", "2026-01-02\n",
		"\n2026-01-02", "2026-0a-02", "202６-01-02", "9999-99-99", "0000-00-00", "2026-01-020", "2026--01-02"} {
		if IsStoredDateShape(value) != datePattern.MatchString(value) {
			t.Errorf("%q: shape %v, pattern %v", value, IsStoredDateShape(value), datePattern.MatchString(value))
		}
	}
}
