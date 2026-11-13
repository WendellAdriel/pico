package packages

import (
	"slices"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
)

const mirroredPackages = `[
  {"name": "acme/lib", "version": "dev-feature/x", "source": {"type": "git", "url": "https://github.com/acme/lib.git", "reference": "abc",
   "mirrors": [{"url": "https://mirror.test/%package%/%normalizedUrl%.%type%", "preferred": true}, {"url": "https://other.test/%normalizedUrl%", "preferred": false}]},
   "dist": {"type": "zip", "url": "https://api.test/%package%/%version%/%reference%.%type%", "reference": "not-hex!",
   "mirrors": [{"url": "https://dist.test/%package%/%prettyVersion%/%reference%.zip", "preferred": false}, {"url": "https://first.test/%package%.zip", "preferred": true}]}},
  {"name": "acme/hg", "version": "1.0.0", "source": {"type": "hg", "url": "https://bitbucket.org/acme/hg/", "reference": "1",
   "mirrors": [{"url": "https://hg.test/%normalizedUrl%", "preferred": false}]}},
  {"name": "acme/svn", "version": "1.0.0", "source": {"type": "svn", "url": "https://svn.test/x y", "reference": "1",
   "mirrors": [{"url": "https://svn-mirror.test/%normalizedUrl%", "preferred": true}]},
   "dist": {"type": "zip", "url": "https://api.test/plain.zip", "reference": "0123abc"}},
  {"name": "acme/unicode", "version": "1.0.0", "source": {"type": "git", "url": "https://git.test/caf\u00e9/\u212aelvin", "reference": "1",
   "mirrors": [{"url": "https://git-mirror.test/%normalizedUrl%", "preferred": true}]}}
]`

// The URL lists must match getDistUrls and getSourceUrls, mirrors and placeholders included.
func TestURLsMatchComposer(t *testing.T) {
	var want []struct {
		Dist   []string `json:"dist"`
		Source []string `json:"source"`
	}
	testphp.Composer(t, `
		$loader = new Composer\Package\Loader\ArrayLoader();
		$out = [];
		foreach (json_decode($input, true) as $config) {
			$package = $loader->load($config);
			$out[] = ['dist' => $package->getDistUrls(), 'source' => $package->getSourceUrls()];
		}
		echo json_encode($out);
	`, mirroredPackages, &want)
	decoded, err := phpjson.DecodeString(mirroredPackages, true)
	if err != nil {
		t.Fatal(err)
	}
	for i, config := range decoded.(*phpjson.Array).Values() {
		pkg, err := Loader{}.Load(config.(*phpjson.Array), KindComplete)
		if err != nil {
			t.Fatal(err)
		}
		data := pkg.Data()
		if got := data.DistURLs(); !slices.Equal(got, want[i].Dist) {
			t.Errorf("%d dist: got %q, want %q", i, got, want[i].Dist)
		}
		if got := data.SourceURLs(); !slices.Equal(got, want[i].Source) {
			t.Errorf("%d source: got %q, want %q", i, got, want[i].Source)
		}
	}
	if len(want) != 4 || len(want[0].Dist) != 3 || len(want[0].Source) != 3 {
		t.Fatalf("Composer returned %v", want)
	}
}
