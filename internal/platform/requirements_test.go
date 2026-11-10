package platform

import (
	"slices"
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
)

// The PHP side of TestRequirementsMatchComposer: Installer's platform extraction over a root package's
// require and require-dev, and Locker reading them back with and without dev.
const requirementsScript = `
use Composer\Installer;
use Composer\Package\Loader\ArrayLoader;
use Composer\Package\Locker;

$extract = \Closure::bind(function ($links) { return $this->extractPlatformRequirements($links); }, (new ReflectionClass(Installer::class))->newInstanceWithoutConstructor(), Installer::class);
$locker = (new ReflectionClass(Locker::class))->newInstanceWithoutConstructor();
$setLock = \Closure::bind(function ($data) { $this->loader = new ArrayLoader(null, true); $this->lockDataCache = $data; }, $locker, Locker::class);
$flags = JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE;
$results = array();
foreach ($input['cases'] as $case) {
	$package = (new ArrayLoader())->load(json_decode($case, true));
	$platform = $extract($package->getRequires());
	$platformDev = $extract($package->getDevRequires());
	$setLock(array('platform' => $platform, 'platform-dev' => $platformDev));
	$links = function ($withDev) use ($locker) {
		return array_map('strval', array_values($locker->getPlatformRequirements($withDev)));
	};
	$results[] = array(
		'platform' => json_encode($platform, $flags),
		'platformDev' => json_encode($platformDev, $flags),
		'locked' => $links(false),
		'lockedDev' => $links(true),
	);
}
echo json_encode($results);
`

func TestRequirementsMatchComposer(t *testing.T) {
	cases := []string{
		`{"name": "a/b", "version": "1.0.0"}`,
		`{"name": "a/b", "version": "1.0.0", "require": {"php": "^8.1", "ext-json": "*", "c/d": "^1"}}`,
		`{"name": "a/b", "version": "1.0.0", "require": {"PHP": ">=7.4", "Ext-Mbstring": "*", "lib-icu": "^70 || ^72"}, "require-dev": {"ext-xdebug": "^3", "php": "^8.2"}}`,
		`{"name": "a/b", "version": "1.0.0", "require-dev": {"ext-pcov": "*", "composer-plugin-api": "^2", "composer-runtime-api": "^2.2"}}`,
		`{"name": "a/b", "version": "1.0.0", "require": {"php-64bit": "*", "hhvm": "*", "ext-zend-opcache": "*", "e/f": "*", "ext-k\u212a": "*"}}`,
		`{"name": "a/b", "version": "1.0.0", "require": {"ext-json": "self.version", "php": "8.1.*@dev"}, "require-dev": {"ext-json": "^1"}}`,
	}
	var out []struct {
		Platform    string   `json:"platform"`
		PlatformDev string   `json:"platformDev"`
		Locked      []string `json:"locked"`
		LockedDev   []string `json:"lockedDev"`
	}
	testphp.Composer(t, requirementsScript, map[string]any{"cases": cases}, &out)

	for i, c := range cases {
		pkg, err := packages.Loader{}.Load(decodeArray(t, []byte(c)), packages.KindComplete)
		if err != nil {
			t.Fatal(err)
		}
		platform := Requirements(pkg.Links(packages.Require))
		platformDev := Requirements(pkg.Links(packages.DevRequire))
		lock := phpjson.NewArray()
		lock.SetString("platform", platform)
		lock.SetString("platform-dev", platformDev)
		for _, check := range []struct {
			name      string
			got, want any
		}{
			{"platform", encodeJSON(platform), out[i].Platform},
			{"platform-dev", encodeJSON(platformDev), out[i].PlatformDev},
			{"locked", lockStrings(t, lock, false), out[i].Locked},
			{"locked with dev", lockStrings(t, lock, true), out[i].LockedDev},
		} {
			got, want := check.got, check.want
			if gs, ok := got.([]string); ok {
				if !slices.Equal(gs, want.([]string)) {
					t.Errorf("case %d %s: got %q, want %q", i, check.name, gs, want)
				}
			} else if got != want {
				t.Errorf("case %d %s: got %v, want %v", i, check.name, got, want)
			}
		}
	}
}

func lockStrings(t *testing.T, lock *phpjson.Array, withDev bool) []string {
	t.Helper()
	links, err := LockRequirements(lock, withDev)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, link := range links {
		out = append(out, link.String())
	}
	return out
}

func encodeJSON(v any) string {
	return phpjson.MustEncode(v, phpjson.UnescapedSlashes|phpjson.UnescapedUnicode)
}
