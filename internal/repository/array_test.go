package repository

import (
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
	"github.com/WendellAdriel/pico/internal/version"
)

var arrayPackages = []string{
	`{"name":"Acme/Lib","version":"1.0.0","type":"library","description":"Parses YAML","keywords":["yaml","parser"]}`,
	`{"name":"acme/lib","version":"1.2.0-beta1","provide":{"psr/log-implementation":"1.0"}}`,
	`{"name":"acme/lib","version":"dev-main","extra":{"branch-alias":{"dev-main":"2.x-dev"}},"replace":{"acme/old":"self.version"}}`,
	`{"name":"acme/tool","version":"0.3.0","type":"composer-plugin","abandoned":"acme/new","description":"A tool"}`,
	`{"name":"other/log","version":"3.0.0","provide":{"psr/log-implementation":"3.0"},"abandoned":true}`,
	`{"name":"other/kit","version":"1.0.0-RC1","keywords":["toolkit"]}`,
}

type arrayQuery struct {
	Names         map[string]*string         `json:"names"`
	Order         []string                   `json:"order"`
	Acceptable    []string                   `json:"acceptable"`
	Flags         map[string]int             `json:"flags"`
	AlreadyLoaded map[string]map[string]bool `json:"alreadyLoaded"`
}

var arrayQueries = []arrayQuery{
	{Names: map[string]*string{"acme/lib": nil}, Order: []string{"acme/lib"}, Acceptable: []string{"stable"}},
	{Names: map[string]*string{"acme/lib": str("^2.0@dev")}, Order: []string{"acme/lib"}, Acceptable: []string{"stable", "dev"}},
	{Names: map[string]*string{"acme/lib": str(">=1.1"), "missing/pkg": nil}, Order: []string{"acme/lib", "missing/pkg"}, Acceptable: []string{"stable"}, Flags: map[string]int{"acme/lib": 10}},
	{Names: map[string]*string{"acme/lib": nil, "other/kit": nil}, Order: []string{"acme/lib", "other/kit"}, Acceptable: []string{"stable", "RC"}, AlreadyLoaded: map[string]map[string]bool{"acme/lib": {"1.0.0.0": true}}},
	{Names: map[string]*string{"acme/old": nil}, Order: []string{"acme/old"}, Acceptable: []string{"dev"}},
	{Names: map[string]*string{"acme/lib": str("dev-main")}, Order: []string{"acme/lib"}, Acceptable: []string{"dev"}},
}

var arraySearches = []struct {
	Query string  `json:"query"`
	Mode  int     `json:"mode"`
	Type  *string `json:"type"`
}{
	{"yaml", 0, nil}, {"tool kit", 0, nil}, {"acme", 1, nil}, {"lib", 0, str("library")}, {"a.me", 0, nil},
	{"^acme/", 1, nil}, {"oth", 2, nil}, {"ACME", 2, nil}, {" ", 0, nil}, {"tool", 0, str("composer-plugin")},
}

const arrayScript = `
use Composer\Package\Loader\ArrayLoader;
use Composer\Package\AliasPackage;
use Composer\Repository\ArrayRepository;
use Composer\Semver\VersionParser;
use Composer\Semver\Constraint\Constraint;
$loader = new ArrayLoader();
$repo = new ArrayRepository();
foreach ($input['packages'] as $json) {
	$repo->addPackage($loader->load(json_decode($json, true)));
}
$parser = new VersionParser();
$describe = function ($p) { return $p->getName().' '.$p->getVersion().($p instanceof AliasPackage ? ' alias' : ''); };
$out = ['name' => $repo->getRepoName(), 'loads' => [], 'finds' => [], 'searches' => [], 'providers' => []];
foreach ($input['queries'] as $q) {
	$map = [];
	foreach ($q['order'] as $name) {
		$map[$name] = $q['names'][$name] === null ? null : $parser->parseConstraints($q['names'][$name]);
	}
	$res = $repo->loadPackages($map, array_fill_keys($q['acceptable'], true), $q['flags'] ?? [], $q['alreadyLoaded'] ?? []);
	$out['loads'][] = ['names' => $res['namesFound'], 'packages' => array_values(array_map($describe, $res['packages']))];
}
foreach ([['acme/lib', null], ['ACME/LIB', '^1.0'], ['acme/lib', '2.x-dev'], ['nope', null]] as [$name, $c]) {
	$out['finds'][] = array_map($describe, $repo->findPackages($name, $c));
}
foreach ($input['searches'] as $s) {
	$out['searches'][] = $repo->search($s['query'], $s['mode'], $s['type']);
}
foreach (['psr/log-implementation', 'acme/lib'] as $name) {
	$out['providers'][] = array_values($repo->getProviders($name));
}
echo json_encode($out);
`

type arrayOutput struct {
	Name  string `json:"name"`
	Loads []struct {
		Names    []string `json:"names"`
		Packages []string `json:"packages"`
	} `json:"loads"`
	Finds     [][]string         `json:"finds"`
	Searches  [][]map[string]any `json:"searches"`
	Providers [][]map[string]any `json:"providers"`
}

func str(s string) *string { return &s }

func describe(p packages.Interface) string {
	s := p.Name() + " " + p.Version()
	if _, ok := p.(*packages.Alias); ok {
		s += " alias"
	}
	return s
}

func loadArrayRepo(t *testing.T, configs []string) *Array {
	t.Helper()
	repo, err := NewArray()
	if err != nil {
		t.Fatal(err)
	}
	for _, config := range configs {
		data, err := phpjson.DecodeString(config, true)
		if err != nil {
			t.Fatal(err)
		}
		pkg, err := packages.Loader{}.Load(data.(*phpjson.Array), packages.KindComplete)
		if err != nil {
			t.Fatal(err)
		}
		if err := repo.AddPackage(pkg); err != nil {
			t.Fatal(err)
		}
	}
	return repo
}

func parseOrNil(t *testing.T, s *string) version.Constraint {
	t.Helper()
	if s == nil {
		return nil
	}
	c, err := version.ParseConstraints(*s)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestArrayRepositoryMatchesComposer(t *testing.T) {
	var want arrayOutput
	testphp.Composer(t, arrayScript, map[string]any{"packages": arrayPackages, "queries": arrayQueries, "searches": arraySearches}, &want)
	repo := loadArrayRepo(t, arrayPackages)
	if got := repo.Name(); got != want.Name {
		t.Errorf("Name() = %q, Composer %q", got, want.Name)
	}
	for i, q := range arrayQueries {
		req := LoadRequest{Acceptable: map[string]bool{}, Flags: phpjson.NewArray(), AlreadyLoaded: q.AlreadyLoaded}
		for _, name := range q.Order {
			req.Names = append(req.Names, Wanted{Name: name, Constraint: parseOrNil(t, q.Names[name])})
		}
		for _, s := range q.Acceptable {
			req.Acceptable[s] = true
		}
		for name, flag := range q.Flags {
			req.Flags.SetString(name, int64(flag))
		}
		res, err := repo.LoadPackages(req)
		if err != nil {
			t.Fatal(err)
		}
		assertJSON(t, "LoadPackages names", i, res.NamesFound, want.Loads[i].Names)
		assertJSON(t, "LoadPackages packages", i, describeAll(res.Packages), want.Loads[i].Packages)
	}
	finds := []struct {
		name       string
		constraint *string
	}{{"acme/lib", nil}, {"ACME/LIB", str("^1.0")}, {"acme/lib", str("2.x-dev")}, {"nope", nil}}
	for i, f := range finds {
		found, err := repo.FindPackages(f.name, parseOrNil(t, f.constraint))
		if err != nil {
			t.Fatal(err)
		}
		assertJSON(t, "FindPackages", i, describeAll(found), want.Finds[i])
	}
	for i, s := range arraySearches {
		results, err := repo.Search(s.Query, SearchMode(s.Mode), s.Type)
		if err != nil {
			t.Fatal(err)
		}
		assertJSON(t, "Search", i, searchJSON(results), want.Searches[i])
	}
	for i, name := range []string{"psr/log-implementation", "acme/lib"} {
		providers, err := repo.Providers(name)
		if err != nil {
			t.Fatal(err)
		}
		assertJSON(t, "Providers", i, providersJSON(providers), want.Providers[i])
	}
}

func TestArrayRepositoryRejectsForeignPackages(t *testing.T) {
	first := loadArrayRepo(t, arrayPackages[:1])
	second, _ := NewArray()
	pkgs, _ := first.Packages()
	err := second.AddPackage(pkgs[0])
	want := `Package "Acme/Lib" cannot be added to repository "array repo (defining 0 package)" as it is already in repository "array repo (defining 1 package)".`
	if err == nil || err.Error() != want {
		t.Fatalf("AddPackage error = %v, want %s", err, want)
	}
}
