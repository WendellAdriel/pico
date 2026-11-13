package download

import (
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
)

// TestInstallSourcesMatchComposer runs DownloadManager::getAvailableSources over every combination of
// package kind, previous install and preferred-install value.
func TestInstallSourcesMatchComposer(t *testing.T) {
	type sourceCase struct {
		Source    bool   `json:"source"`
		Dist      bool   `json:"dist"`
		Dev       bool   `json:"dev"`
		Prev      string `json:"prev"`
		PrevDev   bool   `json:"prevDev"`
		Preferred any    `json:"preferred"`
	}
	preferredValues := []any{"auto", "source", "dist", map[string]string{"acme/*": "dist"}, map[string]string{"ACME/PKG": "auto"}, map[string]string{"other/*": "dist", "*": "source"}}
	var cases []sourceCase
	for _, kinds := range [][2]bool{{true, true}, {true, false}, {false, true}} {
		for _, dev := range []bool{false, true} {
			for _, prev := range []string{"", "source", "dist"} {
				for _, prevDev := range []bool{false, true} {
					for _, preferred := range preferredValues {
						cases = append(cases, sourceCase{kinds[0], kinds[1], dev, prev, prevDev, preferred})
					}
				}
			}
		}
	}
	var want [][]string
	testphp.Composer(t, `
		$io = new Composer\IO\NullIO();
		$results = [];
		foreach ($input as $case) {
			$dm = new Composer\Downloader\DownloadManager($io);
			$preferred = $case['preferred'];
			if ($preferred === 'dist') { $dm->setPreferDist(true); }
			if ($preferred === 'source') { $dm->setPreferSource(true); }
			if (is_array($preferred)) { $dm->setPreferences($preferred); }
			$version = $case['dev'] ? 'dev-main' : '1.0.0.0';
			$package = new Composer\Package\Package('acme/pkg', $version, $case['dev'] ? 'dev-main' : '1.0.0');
			if ($case['source']) { $package->setSourceType('git'); }
			if ($case['dist']) { $package->setDistType('zip'); }
			$prev = null;
			if ($case['prev'] !== '') {
				$prevVersion = $case['prevDev'] ? 'dev-old' : '0.9.0.0';
				$prev = new Composer\Package\Package('acme/pkg', $prevVersion, $case['prevDev'] ? 'dev-old' : '0.9.0');
				$prev->setInstallationSource($case['prev']);
			}
			$method = new ReflectionMethod($dm, 'getAvailableSources');
			$results[] = $method->invoke($dm, $package, $prev);
		}
		echo json_encode($results);
	`, cases, &want)
	for i, c := range cases {
		preferred := c.Preferred
		if rules, ok := c.Preferred.(map[string]string); ok {
			ordered := phpjson.NewObject()
			// Each map has at most one pattern besides "*", which Composer's maps list last.
			for pattern, value := range rules {
				if pattern != "*" {
					ordered.SetString(pattern, value)
				}
			}
			if value, ok := rules["*"]; ok {
				ordered.SetString("*", value)
			}
			preferred = ordered
		}
		pkg := Candidate{Name: "acme/pkg", Dev: c.Dev}
		if c.Source {
			pkg.SourceType = "git"
		}
		if c.Dist {
			pkg.DistType = "zip"
		}
		var prev *Previous
		if c.Prev != "" {
			prev = &Previous{Source: c.Prev, Dev: c.PrevDev}
		}
		got, err := InstallSources(pkg, prev, preferred)
		if err != nil || strings.Join(got, " ") != strings.Join(want[i], " ") {
			t.Errorf("case %+v: got %v (%v), Composer %v", c, got, err, want[i])
		}
	}
}
