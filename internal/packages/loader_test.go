package packages

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
)

// The PHP side of TestLoaderMatchesComposer: each config through ArrayLoader and ArrayDumper.
const loaderScript = `
use Composer\Package\Loader\ArrayLoader;
use Composer\Package\Dumper\ArrayDumper;
use Composer\Package\AliasPackage;

ini_set('display_errors', 'stderr');
set_error_handler(function () { return true; });
$dumper = new ArrayDumper();
$describe = function ($package) use ($dumper) {
	$links = array();
	foreach ($package->getRequires() + $package->getDevRequires() as $link) {
		$links[] = (string) $link;
	}
	$result = array(
		'class' => get_class($package),
		'name' => $package->getName(),
		'version' => $package->getVersion(),
		'stability' => $package->getStability(),
		'dump' => json_encode($dumper->dump($package), JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE),
		'links' => $links,
	);
	$result['names'] = $package->getNames();
	$result['namesWithoutProvides'] = $package->getNames(false);
	$result['pretty'] = $package->getPrettyString();
	$result['string'] = (string) $package;
	$real = $package;
	if ($package instanceof AliasPackage) {
		$result['aliasOf'] = json_encode($dumper->dump($package->getAliasOf()), JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE);
		$real = $package->getAliasOf();
	}
	$real->setSourceDistReferences('fedcba9876543210fedcba9876543210fedcba98');
	$result['newReference'] = json_encode($dumper->dump($real), JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE);
	return $result;
};
$results = array();
foreach ($input['configs'] as $json) {
	$config = json_decode($json, true);
	$row = array();
	foreach (array('Composer\Package\CompletePackage', 'Composer\Package\RootPackage') as $class) {
		try {
			$loader = new ArrayLoader(null, true);
			$row[] = array('ok' => $describe($loader->load($config, $class)));
		} catch (\UnexpectedValueException $e) {
			$row[] = array('error' => $e->getMessage());
		} catch (\Throwable $e) {
			$row[] = array('crash' => get_class($e).': '.$e->getMessage());
		}
	}
	try {
		$loader = new ArrayLoader(null, true);
		$packages = $loader->loadPackages(array($config));
		$row[] = array('ok' => $describe($packages[0]));
	} catch (\UnexpectedValueException $e) {
		$row[] = array('error' => $e->getMessage());
	} catch (\Throwable $e) {
		$row[] = array('crash' => get_class($e).': '.$e->getMessage());
	}
	$results[] = $row;
}
echo json_encode($results);
`

type loaded struct {
	Class                string   `json:"class"`
	Name                 string   `json:"name"`
	Version              string   `json:"version"`
	Stability            string   `json:"stability"`
	Dump                 string   `json:"dump"`
	Links                []string `json:"links"`
	AliasOf              string   `json:"aliasOf,omitempty"`
	Names                []string `json:"names"`
	NamesWithoutProvides []string `json:"namesWithoutProvides"`
	Pretty               string   `json:"pretty"`
	String               string   `json:"string"`
	NewReference         string   `json:"newReference"`
}

type loadResult struct {
	OK    *loaded `json:"ok"`
	Error *string `json:"error"`
	Crash *string `json:"crash"`
}

func TestLoaderMatchesComposer(t *testing.T) {
	configs := append(loaderFixtures(), generatedConfigs(1500)...)
	var out [][3]loadResult
	testphp.Composer(t, loaderScript, map[string]any{"configs": configs}, &out)

	crashes := 0
	for i, raw := range configs {
		decoded, err := phpjson.Decode([]byte(raw), true)
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		config := decoded.(*phpjson.Array)
		for j, want := range out[i] {
			// PHP stops with a TypeError on values Composer's strict types reject; Pico returns an error.
			if want.Crash != nil {
				crashes++
				continue
			}
			var pkg Interface
			if j == 2 {
				var all []Interface
				if all, err = (Loader{LoadOptions: true}).LoadPackages([]*phpjson.Array{config}); err == nil {
					pkg = all[0]
				}
			} else {
				kind := KindComplete
				if j == 1 {
					kind = KindRoot
				}
				pkg, err = Loader{LoadOptions: true}.Load(config, kind)
			}
			label := fmt.Sprintf("config %d (%d) %s", i, j, raw)
			if want.Error != nil || err != nil {
				if want.Error == nil || err == nil || err.Error() != *want.Error {
					t.Errorf("%s\n error %v\n want %s", label, err, deref(want.Error))
				}
				continue
			}
			if got := describe(pkg); !equalLoaded(got, *want.OK) {
				t.Errorf("%s\n got %+v\nwant %+v", label, got, *want.OK)
			}
		}
	}
	t.Logf("%d configs, %d PHP type errors skipped", len(configs), crashes)
}

func describe(pkg Interface) loaded {
	classes := map[Kind]string{KindComplete: "Composer\\Package\\CompletePackage", KindRoot: "Composer\\Package\\RootPackage"}
	got := loaded{
		Class: classes[pkg.Data().Kind], Name: pkg.Name(), Version: pkg.Version(), Stability: pkg.Stability(),
		Dump: phpjson.MustEncode(Dump(pkg), phpjson.UnescapedSlashes|phpjson.UnescapedUnicode),
	}
	if alias, ok := pkg.(*Alias); ok {
		got.Class = "Composer\\Package\\CompleteAliasPackage"
		if alias.AliasOf().Kind == KindRoot {
			got.Class = "Composer\\Package\\RootAliasPackage"
		}
		got.AliasOf = phpjson.MustEncode(Dump(alias.AliasOf()), phpjson.UnescapedSlashes|phpjson.UnescapedUnicode)
	}
	for _, linkType := range []string{Require, DevRequire} {
		for _, link := range pkg.Links(linkType) {
			got.Links = append(got.Links, link.String())
		}
	}
	got.Names, got.NamesWithoutProvides = names(pkg, true), names(pkg, false)
	got.Pretty, got.String = PrettyString(pkg), UniqueName(pkg)
	if alias, ok := pkg.(*Alias); ok {
		got.String = alias.String()
	}
	pkg.Data().SetSourceDistReferences("fedcba9876543210fedcba9876543210fedcba98")
	got.NewReference = phpjson.MustEncode(Dump(pkg.Data()), phpjson.UnescapedSlashes|phpjson.UnescapedUnicode)
	return got
}

func equalLoaded(a, b loaded) bool {
	return slices.Equal(a.Links, b.Links) && slices.Equal(a.Names, b.Names) && slices.Equal(a.NamesWithoutProvides, b.NamesWithoutProvides) &&
		a.Class == b.Class && a.Name == b.Name && a.Version == b.Version && a.Stability == b.Stability && a.Dump == b.Dump &&
		a.AliasOf == b.AliasOf && a.Pretty == b.Pretty && a.String == b.String && a.NewReference == b.NewReference
}

func loaderFixtures() []string {
	return []string{
		`{}`,
		`{"name": "a/b"}`,
		`{"name": "a/b", "version": ["1.0"]}`,
		`{"name": "a/b", "version": 1}`,
		`{"name": "a/b", "version": 1.5}`,
		`{"name": "a/b", "version": true}`,
		`{"name": "a/b", "version": "not a version"}`,
		`{"name": "A/B", "version": "1.0.0", "version_normalized": "1.0.0.0"}`,
		`{"name": "a/b", "version": "dev-main", "version_normalized": "9999999-dev"}`,
		`{"name": "a/b", "version": "dev-main", "default-branch": true}`,
		`{"name": "a/b", "version": "dev-1.x", "default-branch": true}`,
		`{"name": "a/b", "version": "dev-v1.x", "default-branch": true}`,
		`{"name": "a/b", "version": "dev-main", "extra": {"branch-alias": {"dev-main": "2.1.x-dev"}}}`,
		`{"name": "a/b", "version": "dev-MAIN", "extra": {"branch-alias": {"dev-main": "2.1-dev"}}}`,
		`{"name": "a/b", "version": "1.x-dev", "extra": {"branch-alias": {"1.x-dev": "2.0.x-dev"}}}`,
		`{"name": "a/b", "version": "1.x-dev", "extra": {"branch-alias": {"1.x-dev": "1.2.x-dev"}}}`,
		`{"name": "a/b", "version": "dev-main", "extra": {"branch-alias": {"dev-main": "9999999-dev"}}}`,
		`{"name": "a/b", "version": "dev-main", "extra": {"branch-alias": {"dev-main": "foo-dev"}}}`,
		`{"name": "a/b", "version": "dev-main", "extra": {"branch-alias": {"dev-main": "1.0"}}}`,
		`{"name": "a/b", "version": "dev-main", "extra": {"branch-alias": "x"}}`,
		`{"name": "a/b", "version": "1.0", "require": {"PHP": ">=8.1", "a/b": "*", "c/d": "self.version", "e/f": "^1 || ^2", "g/h": 5, "i/j": "<>1"}}`,
		`{"name": "a/b", "version": "1.0", "require": {"x/y": "not valid"}}`,
		`{"name": "a/b", "version": "1.0", "require": "x"}`,
		`{"name": "a/b", "version": "1.0", "require-dev": {"x/y": "~1.2"}, "conflict": {"z/z": "<1"}, "provide": {"p/p": "self.version"}, "replace": {"r/r": "self.version", "s/s": "1.*"}}`,
		`{"name": "a/b", "version": "dev-main", "provide": {"p/p": "self.version"}, "replace": {"r/r": "self.version"}, "require": {"q/q": "self.version"}, "extra": {"branch-alias": {"dev-main": "3.x-dev"}}}`,
		`{"name": "a/b", "version": "1.0", "type": "Composer-Plugin", "target-dir": "../x/./y/", "bin": ["/bin/a", "b"], "installation-source": "dist"}`,
		`{"name": "a/b", "version": "1.0", "bin": "/bin/one"}`,
		`{"name": "a/b", "version": "1.0", "source": {"type": "git", "url": "https://github.com/a/b.git", "reference": "abc", "mirrors": [{"url": "x", "preferred": true}]}}`,
		`{"name": "a/b", "version": "1.0", "source": {"type": "git", "url": "u"}}`,
		`{"name": "a/b", "version": "1.0", "source": "git"}`,
		`{"name": "a/b", "version": "1.0", "source": {"type": "git", "url": "u", "reference": 12}}`,
		`{"name": "a/b", "version": "1.0", "dist": {"type": "zip", "url": "https://x/y.zip", "reference": "r", "shasum": "s"}}`,
		`{"name": "a/b", "version": "1.0", "dist": {"type": "", "url": ""}}`,
		`{"name": "a/b", "version": "1.0", "dist": {"type": "zip"}}`,
		`{"name": "a/b", "version": "1.0", "suggest": {"z/z": "self.version", "a/a": " self.version\n", "10": "x", "9": "y", "1.5": "z"}}`,
		`{"name": "a/b", "version": "1.0", "time": "2024-01-02T03:04:05+02:00", "published-time": 1700000000}`,
		`{"name": "a/b", "version": "1.0", "time": "2024-01-02 03:04:05"}`,
		`{"name": "a/b", "version": "1.0", "time": "2024-01-02"}`,
		`{"name": "a/b", "version": "1.0", "time": "1700000000"}`,
		`{"name": "a/b", "version": "1.0", "time": "0"}`,
		`{"name": "a/b", "version": "1.0", "time": "2024-01-02T03:04:05.123456Z", "published-time": ""}`,
		`{"name": "a/b", "version": "1.0", "time": "garbage"}`,
		`{"name": "a/b", "version": "1.0", "time": "2024-01-02 03:04:05 UTC"}`,
		`{"name": "a/b", "version": "1.0", "time": "2024-01-02 03:04:05.5 GMT"}`,
		`{"name": "a/b", "version": "1.0", "notification-url": "https://packagist.org/downloads/", "autoload": {"psr-4": {"A\\": "src/"}}, "autoload-dev": [], "include-path": ["x"], "php-ext": {"extension-name": "x"}}`,
		`{"name": "a/b", "version": "1.0", "archive": {"name": "n", "exclude": ["/tests"]}, "scripts": {"test": "phpunit", "all": ["@test", "x"]}}`,
		`{"name": "a/b", "version": "1.0", "description": "d", "homepage": "h", "keywords": ["b", "A", "10", "9", 3], "license": "MIT", "authors": [{"name": "x"}], "support": {"issues": "i"}, "funding": [{"type": "github"}]}`,
		`{"name": "a/b", "version": "1.0", "license": ["MIT", "GPL-2.0-only"], "abandoned": "c/d"}`,
		`{"name": "a/b", "version": "1.0", "abandoned": true}`,
		`{"name": "a/b", "version": "1.0", "abandoned": ""}`,
		`{"name": "a/b", "version": "1.0", "transport-options": {"ssl": {"verify_peer": false}, "prevent_url_access_callable": "x", "prevent_ip_access_callable": "y"}}`,
		`{"name": "a/b", "version": "1.0", "dist": {"type": "zip", "url": "https://codeberg.org/a/b/archive/0123456789abcdef0123456789abcdef01234567.zip", "reference": "0123456789abcdef0123456789abcdef01234567"}}`,
		`{"name": "a/b", "version": "1.0", "dist": {"type": "zip", "url": "https://GitLab.com/api/v4/projects/a%2Fb/repository/archive.zip?SHA=0123456789ABCDEF0123456789abcdef01234567", "reference": "x"}}`,
		`{"name": "a/b", "version": "1.0", "dist": {"type": "zip", "url": "https://bitbucket.org/a/b/get/0123456789abcdef0123456789abcdef01234567.zip?x=1", "reference": "0"}}`,
		`{"name": "a/b", "version": "1.0", "dist": {"type": "zip", "url": "https://github.com/a/b/0123456789abcdef0123456789abcdef012345678/x0123456789abcdef0123456789abcdef01234567.tar"}}`,
		`{"name": "a/b", "version": "1.0", "dist": {"type": "zip", "url": "https://example.com/0123456789abcdef0123456789abcdef01234567.zip", "reference": "0123456789abcdef0123456789abcdef01234567"}}`,
		`{"name": "a/b", "version": "1.0", "dist": {"type": "zip", "url": "https://example.com/x.zip", "reference": "0"}}`,
		`{"name": "a/b", "version": "1.0", "dist": {"type": "zip", "url": "https://example.com/x.zip", "reference": ""}}`,
		`{"name": "a/b", "version": "1.0", "description": 5, "homepage": [], "keywords": "x", "authors": "y", "funding": "z", "support": "s"}`,
	}
}

// generatedConfigs mixes valid and odd values for every key ArrayLoader reads.
func generatedConfigs(n int) []string {
	rng := rand.New(rand.NewPCG(4, 4)) // #nosec G404 -- seeded, repeatable test data.
	values := map[string][]string{
		"name":               {`"a/b"`, `"Vendor/Pkg"`, `"x"`},
		"version":            {`"1.0.0"`, `"v2.3"`, `"dev-main"`, `"1.x-dev"`, `"2.0.0-beta1"`, `"dev-feature/x"`, `"1.0.0+build"`, `"3.0-RC2"`, `1`, `"9999999-dev"`, `"dev-2.x"`},
		"version_normalized": {`"1.0.0.0"`, `"9999999-dev"`, `"dev-main"`},
		"type":               {`"library"`, `"Metapackage"`, `""`, `"composer-plugin"`},
		"require":            {`{"php": "^8.1", "ext-json": "*"}`, `{"a/c": "self.version"}`, `{"b/c": "dev-main as 1.0.x-dev"}`, `{"Q/R": "^1.0@beta || ~2"}`, `{}`, `[]`},
		"require-dev":        {`{"phpunit/phpunit": "^10"}`, `{"c/d": "self.version"}`},
		"conflict":           {`{"x/y": "<1.5"}`},
		"provide":            {`{"psr/log-implementation": "1.0"}`, `{"p/q": "self.version"}`},
		"replace":            {`{"r/s": "self.version"}`, `{"t/u": "*"}`},
		"extra":              {`{"branch-alias": {"dev-main": "1.0.x-dev"}}`, `{"branch-alias": {"dev-main": "2.x-dev", "1.x-dev": "1.5.x-dev"}}`, `{"laravel": {"providers": ["P"]}}`, `[]`},
		"default-branch":     {`true`, `false`, `"true"`},
		"bin":                {`["bin/x"]`, `"/bin/y"`},
		"source":             {`{"type": "git", "url": "https://github.com/a/b.git", "reference": "0123456789abcdef0123456789abcdef01234567"}`},
		"dist":               {`{"type": "zip", "url": "https://api.github.com/repos/a/b/zipball/0123456789abcdef0123456789abcdef01234567", "reference": "0123456789abcdef0123456789abcdef01234567", "shasum": ""}`},
		"suggest":            {`{"ext-intl": "for i18n", "b/a": "self.version"}`},
		"time":               {`"2023-05-06T07:08:09+00:00"`, `"2023-05-06 07:08:09"`, `1690000000`, `""`},
		"autoload":           {`{"psr-4": {"A\\": "src/"}, "files": ["f.php"]}`, `{"classmap": ["lib/"]}`},
		"description":        {`"A package"`, `""`},
		"keywords":           {`["z", "a", "M"]`},
		"license":            {`"MIT"`, `["BSD-3-Clause"]`, `[]`},
		"authors":            {`[{"name": "N", "email": "e@example.com"}]`},
		"scripts":            {`{"post-install-cmd": "X::y", "test": ["@phpunit"]}`},
		"abandoned":          {`true`, `"other/pkg"`, `false`},
		"archive":            {`{"exclude": ["/docs", "!/docs/keep"]}`},
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	// Map order is random; sort for a reproducible corpus.
	slices.Sort(keys)
	configs := make([]string, 0, n)
	for range n {
		var fields []string
		for _, key := range keys {
			if key == "name" || key == "version" || rng.IntN(4) == 0 {
				options := values[key]
				fields = append(fields, fmt.Sprintf("%q: %s", key, options[rng.IntN(len(options))]))
			}
		}
		rng.Shuffle(len(fields), func(i, j int) { fields[i], fields[j] = fields[j], fields[i] })
		configs = append(configs, "{"+strings.Join(fields, ", ")+"}")
	}
	return configs
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}
