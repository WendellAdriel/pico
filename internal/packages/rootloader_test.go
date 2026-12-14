package packages

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
	"github.com/WendellAdriel/pico/internal/ui"
)

// The PHP side of TestRootLoaderMatchesComposer: each case through RootPackageLoader in a directory
// without a VCS checkout.
const rootLoaderScript = `
use Composer\Config;
use Composer\IO\BufferIO;
use Composer\Package\AliasPackage;
use Composer\Package\Dumper\ArrayDumper;
use Composer\Package\Loader\RootPackageLoader;
use Composer\Repository\RepositoryFactory;

ini_set('display_errors', 'stderr');
set_error_handler(function () { return true; });
$flags = JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE;
$results = array();
foreach ($input['cases'] as $case) {
	putenv('COMPOSER_ROOT_VERSION');
	unset($_SERVER['COMPOSER_ROOT_VERSION'], $_ENV['COMPOSER_ROOT_VERSION']);
	if ($case['env'] !== null) {
		putenv('COMPOSER_ROOT_VERSION='.$case['env']);
		$_SERVER['COMPOSER_ROOT_VERSION'] = $case['env'];
	}
	$io = new BufferIO();
	$config = new Config(false, $input['dir']);
	$config->merge(array('config' => array('home' => $input['dir'], 'cache-dir' => $input['dir'])));
	try {
		$loader = new RootPackageLoader(RepositoryFactory::manager($io, $config), $config, null, null, $io);
		$package = $loader->load(json_decode($case['json'], true), 'Composer\Package\RootPackage', $input['dir']);
		$real = $package instanceof AliasPackage ? $package->getAliasOf() : $package;
		$results[] = array('ok' => array(
			'class' => get_class($package),
			'dump' => json_encode((new ArrayDumper())->dump($package), $flags),
			'aliases' => json_encode($real->getAliases(), $flags),
			'flags' => json_encode($real->getStabilityFlags(), $flags),
			'references' => json_encode($real->getReferences(), $flags),
			'preferStable' => $real->getPreferStable(),
			'config' => json_encode($real->getConfig(), $flags),
			'warnings' => str_replace("\r\n", "\n", $io->getOutput()),
		));
	} catch (\UnexpectedValueException $e) {
		$results[] = array('error' => $e->getMessage());
	} catch (\RuntimeException $e) {
		$results[] = array('error' => $e->getMessage());
	} catch (\InvalidArgumentException $e) {
		$results[] = array('error' => $e->getMessage());
	} catch (\Throwable $e) {
		$results[] = array('crash' => get_class($e).': '.$e->getMessage());
	}
}
echo json_encode($results);
`

type rootLoaded struct {
	Class        string `json:"class"`
	Dump         string `json:"dump"`
	Aliases      string `json:"aliases"`
	Flags        string `json:"flags"`
	References   string `json:"references"`
	PreferStable bool   `json:"preferStable"`
	Config       string `json:"config"`
	Warnings     string `json:"warnings"`
}

type rootCase struct {
	JSON string  `json:"json"`
	Env  *string `json:"env"`
}

func TestRootLoaderMatchesComposer(t *testing.T) {
	dir := t.TempDir()
	var cases []rootCase
	for _, env := range []*string{nil, ptr("1.2-dev"), ptr("dev-main"), ptr("2.0.0"), ptr("0"), ptr("v3.1-DEV")} {
		for _, config := range rootFixtures() {
			cases = append(cases, rootCase{config, env})
		}
	}
	for _, config := range generatedRequires(2000) {
		cases = append(cases, rootCase{config, ptr("1.0.0")})
	}
	var out []struct {
		OK    *rootLoaded `json:"ok"`
		Error *string     `json:"error"`
		Crash *string     `json:"crash"`
	}
	testphp.Composer(t, rootLoaderScript, map[string]any{"cases": cases, "dir": dir}, &out)

	repositories := composerconfig.New(nil, false, dir).Repositories()
	errorCount := 0
	for i, c := range cases {
		want := out[i]
		if want.Crash != nil {
			t.Fatalf("case %d: PHP %s", i, *want.Crash)
		}
		decoded, err := phpjson.Decode([]byte(c.JSON), true)
		if err != nil {
			t.Fatal(err)
		}
		var warnings strings.Builder
		loader := RootLoader{
			Env: func(name string) (string, bool) {
				if name == "COMPOSER_ROOT_VERSION" && c.Env != nil {
					return *c.Env, true
				}
				return "", false
			},
			Guess: func(config *phpjson.Array, dir string) (*VersionData, error) {
				// RootPackageLoader's own guesser has no IO; Factory passes one that has.
				return Guesser{}.Guess(t.Context(), config, dir)
			},
			Dir:          dir,
			Warn:         func(n ui.Notice) { warnings.WriteString(n.Composer + "\n") },
			Repositories: repositories,
		}
		pkg, err := loader.Load(decoded.(*phpjson.Array))
		label := fmt.Sprintf("case %d %s (COMPOSER_ROOT_VERSION %v)", i, c.JSON, phpjson.Nullable(c.Env))
		if want.Error != nil || err != nil {
			errorCount++
			if want.Error == nil || err == nil || err.Error() != *want.Error {
				t.Errorf("%s\n error %v\n want %v", label, err, phpjson.Nullable(want.Error))
			}
			continue
		}
		root := pkg.Data()
		got := rootLoaded{
			Class:        describe(pkg).Class,
			Dump:         encode(Dump(pkg)),
			Aliases:      encode(rootAliases(root.Aliases)),
			Flags:        encode(root.StabilityFlags),
			References:   encode(root.References),
			PreferStable: root.PreferStable,
			Config:       encode(phpjson.OrEmpty(root.Config)),
			Warnings:     warnings.String(),
		}
		if got != *want.OK {
			t.Errorf("%s\n got %+v\nwant %+v", label, got, *want.OK)
		}
	}
	t.Logf("%d cases, %d errors", len(cases), errorCount)
}

func rootFixtures() []string {
	return []string{
		`{}`,
		`{"name": "acme/app"}`,
		`{"name": "acme/app", "type": "project"}`,
		`{"name": "acme/app", "version": "2.1.0"}`,
		`{"name": "Acme/App"}`,
		`{"name": "acme/con"}`,
		`{"name": "acme/app.json"}`,
		`{"name": "acme"}`,
		`{"name": "ext-json"}`,
		`{"name": "AcmeCorp/MyApp"}`,
		`{"name": "acme/app", "require": {"acme/app": "*"}}`,
		`{"name": "Acme/App", "require": {"acme/app": "*"}}`,
		`{"name": "acme/app", "require": {"Foo/Bar": "^1"}}`,
		`{"name": "acme/app", "conflict": {"bad name": "*"}}`,
		`{"name": "acme/app", "require": {"php": ">=8.1", "a/b": "dev-main as 1.0.x-dev", "c/d": "1.0.0-beta1", "e/f": "^2.0@dev", "g/h": "dev-feature#abc123", "i/j": "~1.0@RC || ^2@alpha"}}`,
		`{"name": "acme/app", "minimum-stability": "beta", "require": {"a/b": "1.0.0-alpha1", "c/d": "2.0.0-RC1", "e/f": "1.0.0-beta2 as 1.0.0"}}`,
		`{"name": "acme/app", "minimum-stability": "Dev", "prefer-stable": true, "require": {"a/b": "1.*@beta, >=1.2-alpha", "c/d": "dev-x#0123abcd as 2.0.x-dev"}}`,
		`{"name": "acme/app", "minimum-stability": "bogus", "require": {"a/b": "1.0"}}`,
		`{"name": "acme/app", "require": {"a/b": "1.0 as"}}`,
		`{"name": "acme/app", "require": {"a/b": "1.0 as 2.0 as 3.0"}}`,
		`{"name": "acme/app", "require": {"a/b": "^1 || dev-main as 1.5.x-dev"}}`,
		`{"name": "acme/app", "require-dev": {"x/y": "@dev", "z/z": "2.0.0-beta1@stable"}, "require": {"x/y": "@beta"}}`,
		`{"name": "acme/app", "require": {"x/y": "dev-main@alpha, @beta"}}`,
		`{"name": "acme/app", "prefer-stable": "0", "config": {"sort-packages": true}}`,
		`{"name": "acme/app", "version": "dev-main", "extra": {"branch-alias": {"dev-main": "1.x-dev"}}, "require": {"p/q": "self.version"}}`,
		`{"name": "acme/app", "version": "dev-main", "default-branch": true}`,
		`{"name": "acme/app", "require": "x"}`,
		"{\"name\": \"acme/\u212aelvin\"}",
		"{\"name\": \"acme/app\", \"require\": {\"ext-\u212a\": \"*\"}}",
		"{\"name\": \"acme/app\", \"require\": {\"a/\u017f\": \"1.0\"}}",
	}
}

func rootAliases(aliases []RootAlias) *phpjson.Array {
	list := phpjson.NewArray()
	for _, a := range aliases {
		entry := phpjson.NewArray()
		entry.SetString("package", a.Package)
		entry.SetString("version", a.Version)
		entry.SetString("alias", a.Alias)
		entry.SetString("alias_normalized", a.AliasNormalized)
		list.Append(entry)
	}
	return list
}

func encode(v any) string {
	return phpjson.MustEncode(v, phpjson.UnescapedSlashes|phpjson.UnescapedUnicode)
}

func ptr(s string) *string { return &s }

// generatedRequires builds requirements from versions with the stability flags, references and aliases
// RootPackageLoader extracts, joined by AND and OR separators.
func generatedRequires(n int) []string {
	rng := rand.New(rand.NewPCG(7, 7)) // #nosec G404 -- seeded, repeatable test data.
	pick := func(options ...string) string { return options[rng.IntN(len(options))] }
	atom := func() string {
		v := pick("1.0", "2.*", "^1.2", "~3", "dev-main", "dev-x", "1.x-dev", "1.0.0-beta1", "2.0-RC2", "3.0.0-alpha", ">=1.0", "<2.0-dev", "", "*")
		if rng.IntN(3) == 0 {
			v += pick("@dev", "@beta", "@RC", "@stable", "@Alpha", "@rc")
		}
		if rng.IntN(5) == 0 {
			v += pick("#abc123", "#ABC", "#0123abcdef")
		}
		if rng.IntN(5) == 0 {
			v += pick(" as 1.0.x-dev", " as 2.0.0", " as  dev-y", " as")
		}
		return v
	}
	minimums := []string{"", `"minimum-stability": "dev", `, `"minimum-stability": "beta", `, `"minimum-stability": "RC", `}
	configs := make([]string, 0, n)
	for range n {
		var requires []string
		for i := range 1 + rng.IntN(3) {
			constraint := atom()
			for range rng.IntN(3) {
				constraint += pick(" || ", "|", ", ", " ", ",", "  ||  ") + atom()
			}
			requires = append(requires, fmt.Sprintf("%q: %q", fmt.Sprintf("v/p%d", i), constraint))
		}
		section := pick("require", "require-dev")
		configs = append(configs, fmt.Sprintf(`{"name": "acme/app", %s%q: {%s}}`, pick(minimums...), section, strings.Join(requires, ", ")))
	}
	return configs
}

// Composer's RootPackageLoaderTest::testRootRequiredBranchesArePassedToVcsRepositories (ed09552b2).
func TestRequiredBranches(t *testing.T) {
	decoded, err := phpjson.Decode([]byte(`{"name": "acme/root", "version": "dev-main", "require": {"acme/lib": "dev-feature-x",
		"acme/aliased": "dev-feature-y as 1.2.0", "acme/numeric": "1.0.x-dev", "acme/ref": "dev-feature-z#abcdef1",
		"acme/or": "^2.0 || dev-next", "acme/stable": "^1.0@dev", "acme/self": "self.version"}, "require-dev": {"acme/dev-tool": "dev-wip"}}`), true)
	if err != nil {
		t.Fatal(err)
	}
	root, err := RootLoader{Env: func(string) (string, bool) { return "", false }, Dir: t.TempDir(), Warn: func(ui.Notice) {}}.Load(decoded.(*phpjson.Array))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"acme/lib": {"dev-feature-x"}, "acme/aliased": {"dev-feature-y"}, "acme/numeric": {"1.0.9999999.9999999-dev"},
		"acme/ref": {"dev-feature-z"}, "acme/or": {"dev-next"}, "acme/dev-tool": {"dev-wip"},
	}
	if got := RequiredBranches(root); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("RequiredBranches = %v, want %v", got, want)
	}
}
