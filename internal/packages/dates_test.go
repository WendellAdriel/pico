package packages

import "testing"

// TestParseDateDropsZoneAbbreviations keeps dates PHP would shift, such as EST at -05:00, out of package
// data rather than reading them as UTC.
func TestParseDateDropsZoneAbbreviations(t *testing.T) {
	for _, raw := range []string{"2024-01-02 03:04:05 EST", "2024-01-02 03:04:05 PST", "2024-01-02 03:04:05 CET"} {
		if got := ParseDate(raw); got != nil {
			t.Errorf("ParseDate(%q) = %s, want nil", raw, FormatDate(*got))
		}
	}
}
