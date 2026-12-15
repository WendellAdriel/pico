package advisory

import (
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/version"
)

// Composer #13375 (after 2.11.4): an advisory's upper bound without a stability includes the pre-releases of
// that version, as semver advisories mean, and the constraint still prints as the advisory gives it.
func TestAdvisoryUpperBoundsIncludePreReleases(t *testing.T) {
	for _, c := range []struct {
		affected, version string
		want              bool
	}{
		{"<2.0.0", "2.0.0-RC1", true},
		{"<2.0.0", "2.0.0", false},
		{"<2.0.0", "1.9.9", true},
		{">=3.10.0-beta,<3.10.0", "3.10.0-RC1", true},
		{">=3.10.0-beta,<3.10.0", "3.9.9", false},
		{"<2.0.0-beta", "2.0.0-RC1", false},
		{"<=2.0.0", "2.0.0-RC1", true},
		{"<V2.0", "2.0.0-beta1", true},
		{">=1.0,<1.1|>=2.0,<2.1", "2.1.0-alpha", true},
	} {
		data, err := phpjson.DecodeString(`{"advisoryId": "PKSA-1", "affectedVersions": "`+c.affected+`"}`, true)
		if err != nil {
			t.Fatal(err)
		}
		a := Create("acme/lib", data.(*phpjson.Array))
		normalized, err := version.Normalize(c.version)
		if err != nil {
			t.Fatal(err)
		}
		if got := a.Affected.Matches(version.NewSingle(version.OpEQ, normalized)); got != c.want {
			t.Errorf("%s affects %s: %v, want %v", c.affected, c.version, got, c.want)
		}
		if pretty := a.Affected.PrettyString(); pretty != c.affected {
			t.Errorf("%s prints as %q", c.affected, pretty)
		}
	}
}
