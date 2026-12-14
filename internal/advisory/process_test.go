package advisory

import (
	"testing"

	"github.com/WendellAdriel/pico/internal/policy"
)

// Composer's AuditorTest::testNeedsCompleteAdvisoryLoad at 2.11.4: partial advisories have no severity,
// so an ignored severity needs the complete ones too (87adade7f).
func TestNeedsCompleteLoad(t *testing.T) {
	partial := ByPackage{{Name: "acme/lib", Advisories: []*Advisory{{PackageName: "acme/lib", ID: "PKSA-1"}}}}
	complete := ByPackage{{Name: "acme/lib", Advisories: []*Advisory{{PackageName: "acme/lib", ID: "PKSA-1", Complete: true}}}}
	pksa, cve := []policy.Reason{{Key: "PKSA-1"}}, []policy.Reason{{Key: "CVE-2024-1"}}
	high := []policy.Reason{{Key: "high"}}
	tests := []struct {
		name               string
		advisories         ByPackage
		ignore, severities []policy.Reason
		want               bool
	}{
		{"no advisories", nil, cve, high, false},
		{"complete advisories", complete, cve, high, false},
		{"partial, nothing ignored", partial, nil, nil, false},
		{"partial, PKSA ignored", partial, pksa, nil, false},
		{"partial, CVE ignored", partial, cve, nil, true},
		{"partial, severity ignored", partial, nil, high, true},
	}
	for _, test := range tests {
		if got := NeedsCompleteLoad(test.advisories, test.ignore, test.severities); got != test.want {
			t.Errorf("%s: got %v, want %v", test.name, got, test.want)
		}
	}
}
