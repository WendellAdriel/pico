package repository

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
	"github.com/WendellAdriel/pico/internal/version"
)

const managerScript = `
use Composer\Config;
use Composer\IO\BufferIO;
use Composer\Package\AliasPackage;
use Composer\Package\Dumper\ArrayDumper;
use Composer\Package\Loader\ArrayLoader;
use Composer\Package\Loader\RootPackageLoader;
use Composer\Repository\FilterRepository;
use Composer\Repository\FilesystemRepository;
use Composer\Repository\InstalledFilesystemRepository;
use Composer\Repository\InstalledRepository;
use Composer\Repository\LockArrayRepository;
use Composer\Repository\PackageRepository;
use Composer\Repository\RepositoryFactory;
use Composer\Repository\RootPackageRepository;
use Composer\Json\JsonFile;
use Composer\Semver\VersionParser;
use Composer\Util\HttpDownloader;
$parser = new VersionParser();
$config = new Config(false);
$config->merge(['config' => ['home' => $input['tmp'].'/home', 'cache-dir' => $input['tmp'].'/cache']]);
$names = function ($pkgs) { return array_map(function ($p) { return $p->getName().' '.$p->getVersion().($p instanceof AliasPackage ? ' alias' : ''); }, array_values($pkgs)); };
$fail = function (\Throwable $e) { return ['error' => $e->getMessage()]; };
$out = ['createRepos' => [], 'fromString' => [], 'filters' => [], 'installed' => [], 'filesystem' => [], 'headers' => []];

$create = new ReflectionMethod(RepositoryFactory::class, 'createRepos');
$create->setAccessible(true);
foreach ($input['createRepos'] as $configs) {
	$io = new BufferIO();
	$rm = RepositoryFactory::manager($io, $config, new HttpDownloader($io, $config));
	try {
		$result = [];
		foreach ($create->invoke(null, $rm, $configs) as $name => $repo) {
			$result[] = [(string) $name, (new ReflectionClass($repo))->getShortName()];
		}
	} catch (\Throwable $e) {
		$result = ['error' => $e->getMessage()];
	}
	$out['createRepos'][] = ['result' => $result, 'output' => str_replace("\r\n", "\n", $io->getOutput())];
}

foreach ($input['fromString'] as $case) {
	try {
		$repoConfig = RepositoryFactory::configFromString(new BufferIO(), $config, $case['s'], $case['allow']);
		if (isset($repoConfig['json'])) { $repoConfig['json'] = $repoConfig['json']->getPath(); }
		$out['fromString'][] = $repoConfig;
	} catch (\Throwable $e) {
		$out['fromString'][] = $fail($e);
	}
}

foreach ($input['filters'] as $case) {
	try {
		$repo = new FilterRepository(new PackageRepository(['package' => $input['filterPackages']]), $case);
		$map = [];
		foreach ($input['filterLoad'] as $name) { $map[$name] = null; }
		$loaded = $repo->loadPackages($map, ['stable' => 0, 'dev' => 20], []);
		$out['filters'][] = [
			'packages' => $names($repo->getPackages()),
			'find' => $names($repo->findPackages('acme/lib')),
			'namesFound' => array_values($loaded['namesFound']),
			'loaded' => $names($loaded['packages']),
			'search' => array_column($repo->search('a'), 'name'),
			'providers' => array_keys($repo->getProviders('psr/log-implementation')),
		];
	} catch (\Throwable $e) {
		$out['filters'][] = $fail($e);
	}
}

$first = new PackageRepository(['package' => [['name' => 'a/log', 'version' => '1.0', 'provide' => ['psr/log-implementation' => '1.0'], 'description' => 'first'], ['name' => 'b/log', 'version' => '1.0', 'provide' => ['psr/log-implementation' => '1.0']]]]);
$second = new PackageRepository(['package' => [['name' => 'c/log', 'version' => '1.0', 'provide' => ['psr/log-implementation' => '1.0']], ['name' => 'a/log', 'version' => '2.0', 'provide' => ['psr/log-implementation' => '1.0'], 'description' => 'second']]]);
$composite = new Composer\Repository\CompositeRepository([$first, new Composer\Repository\CompositeRepository([$second])]);
$loaded = $composite->loadPackages(['a/log' => null, 'c/log' => null, 'x/y' => null], ['stable' => 0], []);
$out['composite'] = ['name' => $composite->getRepoName(), 'count' => count($composite), 'providers' => array_values($composite->getProviders('psr/log-implementation')), 'namesFound' => array_values($loaded['namesFound']), 'loaded' => $names($loaded['packages'])];
$loader = new ArrayLoader();
$lock = new LockArrayRepository();
foreach ($input['lock'] as $data) { $lock->addPackage($loader->load($data)); }
$out['installed']['canonical'] = $names($lock->getCanonicalPackages());
$root = new RootPackageRepository($loader->load($input['root'], 'Composer\Package\RootPackage'));
$installed = new InstalledRepository([$root, $lock]);
$out['installed']['name'] = $installed->getRepoName();
foreach ($input['replacers'] as $q) {
	$out['installed']['replacers'][] = $names($installed->findPackagesWithReplacersAndProviders($q[0], $q[1]));
}
try {
	$installed->addRepository(new PackageRepository(['package' => ['name' => 'acme/p', 'version' => '1.0']]));
} catch (\Throwable $e) {
	$out['installed']['addError'] = $e->getMessage();
}

foreach ($input['filesystem'] as $i => $content) {
	$path = $input['tmp'].'/installed'.$i.'.json';
	if ($content !== null) { file_put_contents($path, $content); }
	$repo = new InstalledFilesystemRepository(new JsonFile($path));
	try {
		$out['filesystem'][] = ['packages' => $names($repo->getPackages()), 'name' => $repo->getRepoName(), 'fresh' => $repo->isFresh(), 'dev' => $repo->getDevMode(), 'devNames' => $repo->getDevPackageNames()];
	} catch (\Throwable $e) {
		$out['filesystem'][] = $fail($e);
	}
}

$io = new BufferIO();
$rm = RepositoryFactory::manager($io, $config, new HttpDownloader($io, $config));
foreach ($create->invoke(null, $rm, $input['headerRepos']) as $repo) { $rm->addRepository($repo); }
$loader = new ArrayLoader(null, true);
$dumper = new ArrayDumper();
foreach ($input['headerPackages'] as $data) {
	$package = $loader->load($data);
	$rm->restoreHttpHeaders($package);
	$out['headers'][] = ['restored' => $package->getTransportOptions(), 'removed' => $rm->removeRestorableHttpHeaders($package, $dumper->dump($package))['transport-options'] ?? null];
}
$rm = RepositoryFactory::manager($io, $config, new HttpDownloader($io, $config));
$rm->addRepository(current($create->invoke(null, $rm, [['type' => 'composer', 'url' => 'https://repo.example.org']])));
$package = $loader->load(['name' => 'a/a', 'version' => '1.0', 'dist' => ['type' => 'zip', 'url' => 'https://repo.example.org/a.zip'], 'transport-options' => ['http' => ['header' => []]]]);
$out['headers'][] = ['restored' => $package->getTransportOptions(), 'removed' => $rm->removeRestorableHttpHeaders($package, $dumper->dump($package))['transport-options'] ?? null];
echo json_encode($out);
`

type managerInput struct {
	Tmp            string            `json:"tmp"`
	CreateRepos    []json.RawMessage `json:"createRepos"`
	FromString     []fromStringCase  `json:"fromString"`
	Filters        []json.RawMessage `json:"filters"`
	FilterPackages json.RawMessage   `json:"filterPackages"`
	FilterLoad     []string          `json:"filterLoad"`
	Lock           []json.RawMessage `json:"lock"`
	Root           json.RawMessage   `json:"root"`
	Replacers      [][2]*string      `json:"replacers"`
	Filesystem     []*string         `json:"filesystem"`
	HeaderRepos    json.RawMessage   `json:"headerRepos"`
	HeaderPackages []json.RawMessage `json:"headerPackages"`
}

type fromStringCase struct {
	S     string `json:"s"`
	Allow bool   `json:"allow"`
}

func TestRepositoryManagerMatchesComposer(t *testing.T) {
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, tmp, map[string]string{
		"path/composer.json":   `{"name":"acme/path","version":"1.0.0"}`,
		"repo.json":            `{"packages":{"acme/a":{"1.0.0":{"name":"acme/a","version":"1.0.0"}}}}`,
		"plain.json":           `{"name":"acme/plain"}`,
		"broken.json":          `{"packages":`,
		"artifacts/.gitignore": "",
	})
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	str := func(s string) *string { return &s }
	input := managerInput{
		Tmp: tmp,
		CreateRepos: []json.RawMessage{
			raw(`[{"type":"composer","url":"https://repo.example.org"},{"type":"composer","url":"https://repo.example.org"},{"type":"composer","url":"http://repo.example.org/"}]`),
			raw(`{"named":{"type":"package","package":{"name":"acme/x","version":"1.0"}},"0":{"type":"path","url":` + jsonString(tmp+"/path") + `},"other":{"type":"artifact","url":` + jsonString(tmp+"/artifacts") + `}}`),
			raw(`[{"type":"package","package":{"name":"acme/p","version":"1.0"},"only":["acme/*"]},{"type":"package","package":{"name":"acme/p","version":"1.0"},"canonical":false},{"type":"composer","url":"https://x.test","exclude":["a/b"],"packagist":false}]`),
			raw(`[{"type":"package","package":{"name":"acme/p","version":"1.0"},"only":"acme/*"}]`),
			raw(`[{"type":"package","package":{"name":"acme/p","version":"1.0"},"canonical":"no"}]`),
			raw(`[{"type":"package","package":{"name":"acme/p","version":"1.0"},"only":["a/*"],"exclude":["b/*"]}]`),
			raw(`[{"type":"pear","url":"https://pear.example.org"}]`),
			raw(`[{"type":"unknown"}]`),
			raw(`["https://repo.example.org"]`),
			raw(`[42]`),
			raw(`{"x":{"url":"https://repo.example.org"}}`),
			raw(`[{"type":null}]`),
			raw(`{"a":{"type":"package","package":{"name":"acme/p","version":"1.0"}},"0":{"type":"package","package":{"name":"acme/p","version":"1.0"},"url":"a"}}`),
		},
		FromString: []fromStringCase{
			{S: "https://repo.example.org"}, {S: "HTTP://repo.example.org"}, {S: "httpx"},
			{S: tmp + "/repo.json"}, {S: tmp + "/plain.json"}, {S: tmp + "/plain.json", Allow: true},
			{S: tmp + "/missing.json"}, {S: tmp + "/broken.json"}, {S: `{"type":"vcs","url":"x"}`}, {S: "{bad"},
			{S: "foo"}, {S: "https://user:secret@repo.example.org"}, {S: "ftp://user:secret@example.org/x"}, // #nosec G101 -- fake credentials for redaction.
		},
		FilterPackages: raw(`[{"name":"acme/lib","version":"1.0.0","description":"a lib"},{"name":"acme/lib","version":"dev-main","extra":{"branch-alias":{"dev-main":"2.x-dev"}}},` +
			`{"name":"acme/log","version":"1.0.0","provide":{"psr/log-implementation":"1.0"}},{"name":"other/log","version":"1.0.0","provide":{"psr/log-implementation":"1.0"},"description":"another"}]`),
		Filters: []json.RawMessage{
			raw(`{}`), raw(`{"only":["acme/*"]}`), raw(`{"only":["ACME/LIB"]}`), raw(`{"exclude":["acme/lib","other/*"]}`),
			raw(`{"only":["acme/*"],"canonical":false}`), raw(`{"only":[]}`), raw(`{"exclude":["*"]}`), raw(`{"only":["acme/l?b"]}`),
		},
		FilterLoad: []string{"acme/lib", "other/log", "missing/pkg"},
		Lock: []json.RawMessage{
			raw(`{"name":"acme/lib","version":"dev-main","extra":{"branch-alias":{"dev-main":"2.x-dev"}}}`),
			raw(`{"name":"acme/log","version":"1.5.0","provide":{"psr/log-implementation":"1.0"},"replace":{"acme/old":"self.version"}}`),
			raw(`{"name":"acme/log","version":"1.6.0"}`),
		},
		Root: raw(`{"name":"root/app","version":"1.0.0","provide":{"psr/log-implementation":"3.0"}}`),
		Replacers: [][2]*string{
			{str("ACME/LIB"), nil}, {str("acme/lib"), str("^2.0")}, {str("psr/log-implementation"), nil},
			{str("psr/log-implementation"), str("^3.0")}, {str("acme/old"), str("1.5.0")}, {str("acme/old"), str("<1.0")},
		},
		Filesystem: []*string{
			str(`{"packages":[{"name":"acme/a","version":"1.0.0"},{"name":"acme/b","version":"dev-main","extra":{"branch-alias":{"dev-main":"1.x-dev"}}}],"dev":true,"dev-package-names":["acme/b"]}`),
			str(`[{"name":"acme/a","version":"1.0.0"}]`), str(`{"packages":"x"}`), str(`{"packages":[`), str(`"x"`), nil,
			str(`{"packages":[],"dev":false}`),
		},
		HeaderRepos: raw(`[{"type":"composer","url":"https://repo.example.org","options":{"http":{"header":["X-Token: a"]}}},` +
			`{"type":"composer","url":"https://repo.example.org/sub","options":{"http":{"header":["X-Token: b"]}}},{"type":"composer","url":"https://plain.example.org"}]`),
		HeaderPackages: []json.RawMessage{
			raw(`{"name":"a/a","version":"1.0","dist":{"type":"zip","url":"https://repo.example.org/dist/a.zip"}}`),
			raw(`{"name":"a/b","version":"1.0","dist":{"type":"zip","url":"https://repo.example.org/sub/b.zip"}}`),
			raw(`{"name":"a/c","version":"1.0","dist":{"type":"zip","url":"https://repo.example.org.evil/c.zip"}}`),
			raw(`{"name":"a/d","version":"1.0","dist":{"type":"zip","url":"https://repo.example.org/d.zip"},"transport-options":{"http":{"header":["X-Other: 1"]}}}`),
			raw(`{"name":"a/e","version":"1.0","dist":{"type":"zip","url":"https://plain.example.org/e.zip"},"transport-options":{"ssl":{"verify_peer":false}}}`),
		},
	}
	var want map[string]json.RawMessage
	testphp.Composer(t, managerScript, input, &want)
	got := runManagerScenarios(t, input)
	for _, section := range []string{"composite", "createRepos", "fromString", "filters", "installed", "filesystem", "headers"} {
		if !sameJSON(got[section], want[section]) {
			t.Errorf("%s:\n got %s\nwant %s", section, got[section], want[section])
		}
	}
}

func runManagerScenarios(t *testing.T, input managerInput) map[string]json.RawMessage {
	t.Helper()
	config := composerconfig.New(func(string) (string, bool) { return "", false }, false, t.TempDir())
	newManager := func(io *quietIO) *Manager {
		return NewManager(t.Context(), io, config, nil, os.Environ())
	}
	decode := func(data []byte) any {
		v, err := phpjson.Decode(data, true)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	names := func(pkgs []packages.Interface) []string {
		out := []string{}
		for _, p := range pkgs {
			out = append(out, describe(p))
		}
		return out
	}
	errorOf := func(err error) map[string]string { return map[string]string{"error": err.Error()} }
	out := map[string]json.RawMessage{}

	var created []any
	for _, configs := range input.CreateRepos {
		io := &quietIO{}
		var result any
		repos, err := CreateRepos(newManager(io), decode(configs).(*phpjson.Array))
		if err != nil {
			result = errorOf(err)
		} else {
			list := [][2]string{}
			for _, named := range repos {
				class := className(named.Repo)
				list = append(list, [2]string{named.Name, class[strings.LastIndexByte(class, '\\')+1:]})
			}
			result = list
		}
		created = append(created, map[string]any{"result": result, "output": io.text()})
	}
	out["createRepos"] = mustJSON(t, created)

	var fromString []any
	for _, c := range input.FromString {
		config, err := ConfigFromString(c.S, c.Allow)
		if err != nil {
			fromString = append(fromString, errorOf(err))
			continue
		}
		fromString = append(fromString, json.RawMessage(phpjson.MustEncode(config, 0)))
	}
	out["fromString"] = mustJSON(t, fromString)

	var filters []any
	for _, options := range input.Filters {
		config := phpjson.NewArray()
		config.SetString("package", decode(input.FilterPackages))
		repo, err := NewFilter(NewPackage(config), decode(options).(*phpjson.Array))
		if err != nil {
			filters = append(filters, errorOf(err))
			continue
		}
		pkgs, _ := repo.Packages()
		found, _ := repo.FindPackages("acme/lib", nil)
		req := LoadRequest{Acceptable: map[string]bool{"stable": true, "dev": true}, Flags: phpjson.NewArray()}
		for _, name := range input.FilterLoad {
			req.Names = append(req.Names, Wanted{Name: name})
		}
		loaded, err := repo.LoadPackages(req)
		if err != nil {
			t.Fatal(err)
		}
		search, _ := repo.Search("a", SearchFulltext, nil)
		providers, _ := repo.Providers("psr/log-implementation")
		row := map[string]any{"packages": names(pkgs), "find": names(found), "namesFound": orEmpty(loaded.NamesFound), "loaded": names(loaded.Packages)}
		searchNames, providerNames := []string{}, []string{}
		for _, s := range search {
			searchNames = append(searchNames, s.Name)
		}
		for _, p := range providers {
			providerNames = append(providerNames, p.Name)
		}
		row["search"], row["providers"] = searchNames, providerNames
		filters = append(filters, row)
	}
	out["filters"] = mustJSON(t, filters)

	pkgRepo := func(config string) *Package { return NewPackage(mustDecode(t, config)) }
	composite := NewComposite(
		pkgRepo(`{"package":[{"name":"a/log","version":"1.0","provide":{"psr/log-implementation":"1.0"},"description":"first"},{"name":"b/log","version":"1.0","provide":{"psr/log-implementation":"1.0"}}]}`),
		NewComposite(pkgRepo(`{"package":[{"name":"c/log","version":"1.0","provide":{"psr/log-implementation":"1.0"}},{"name":"a/log","version":"2.0","provide":{"psr/log-implementation":"1.0"},"description":"second"}]}`)),
	)
	loadedC, err := composite.LoadPackages(LoadRequest{Names: []Wanted{{Name: "a/log"}, {Name: "c/log"}, {Name: "x/y"}}, Acceptable: map[string]bool{"stable": true}, Flags: phpjson.NewArray()})
	if err != nil {
		t.Fatal(err)
	}
	count, _ := Count(composite)
	providersC, _ := composite.Providers("psr/log-implementation")
	out["composite"] = mustJSON(t, map[string]any{"name": composite.Name(), "count": count, "providers": providersJSON(providersC), "namesFound": loadedC.NamesFound, "loaded": names(loadedC.Packages)})

	installed := map[string]any{}
	lock := NewLock()
	for _, data := range input.Lock {
		pkg, err := (packages.Loader{}).Load(decode(data).(*phpjson.Array), packages.KindComplete)
		if err != nil {
			t.Fatal(err)
		}
		if err := lock.AddPackage(pkg); err != nil {
			t.Fatal(err)
		}
	}
	canonical, _ := CanonicalPackages(lock)
	installed["canonical"] = names(canonical)
	rootPkg, err := (packages.Loader{}).Load(decode(input.Root).(*phpjson.Array), packages.KindRoot)
	if err != nil {
		t.Fatal(err)
	}
	root, err := NewRootPackage(rootPkg)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := NewInstalled(root, lock)
	if err != nil {
		t.Fatal(err)
	}
	installed["name"] = repo.Name()
	var replacers [][]string
	for _, q := range input.Replacers {
		var constraint version.Constraint
		if q[1] != nil {
			if constraint, err = version.ParseConstraints(*q[1]); err != nil {
				t.Fatal(err)
			}
		}
		found, err := repo.FindPackagesWithReplacersAndProviders(*q[0], constraint)
		if err != nil {
			t.Fatal(err)
		}
		replacers = append(replacers, names(found))
	}
	installed["replacers"] = replacers
	if err := repo.AddRepository(NewPackage(mustDecode(t, `{"package":{"name":"acme/p","version":"1.0"}}`))); err != nil {
		installed["addError"] = err.Error()
	}
	out["installed"] = mustJSON(t, installed)

	var filesystem []any
	for i, content := range input.Filesystem {
		path := input.Tmp + "/go-installed" + string(rune('0'+i)) + ".json" // Composer joins the path with "/".
		if content != nil {
			writeFiles(t, input.Tmp, map[string]string{filepath.Base(path): *content})
		}
		repo := NewInstalledFilesystem(path)
		pkgs, err := repo.Packages()
		if err != nil {
			filesystem = append(filesystem, map[string]string{"error": strings.ReplaceAll(err.Error(), "go-installed", "installed")})
			continue
		}
		var dev any
		if repo.DevMode != nil {
			dev = *repo.DevMode
		}
		filesystem = append(filesystem, map[string]any{"packages": names(pkgs), "name": repo.Name(), "fresh": repo.IsFresh(), "dev": dev, "devNames": orEmpty(repo.DevPackageNames)})
	}
	out["filesystem"] = mustJSON(t, filesystem)

	m := newManager(&quietIO{})
	repos, err := CreateRepos(m, decode(input.HeaderRepos).(*phpjson.Array))
	if err != nil {
		t.Fatal(err)
	}
	for _, named := range repos {
		m.AddRepository(named.Repo)
	}
	var headers []any
	for _, data := range input.HeaderPackages {
		pkg, err := (packages.Loader{LoadOptions: true}).Load(decode(data).(*phpjson.Array), packages.KindComplete)
		if err != nil {
			t.Fatal(err)
		}
		m.RestoreHTTPHeaders(pkg)
		restored := pkg.(*packages.Package).TransportOptions
		removed := get(m.RemoveRestorableHTTPHeaders(pkg, packages.Dump(pkg)), "transport-options")
		headers = append(headers, map[string]json.RawMessage{
			"restored": json.RawMessage(phpjson.MustEncode(orEmptyArray(restored), 0)),
			"removed":  json.RawMessage(phpjson.MustEncode(removed, 0)),
		})
	}
	plain := newManager(&quietIO{})
	plainRepos, err := CreateRepos(plain, mustDecode(t, `[{"type":"composer","url":"https://repo.example.org"}]`))
	if err != nil {
		t.Fatal(err)
	}
	plain.AddRepository(plainRepos[0].Repo)
	pkg, err := (packages.Loader{LoadOptions: true}).Load(mustDecode(t, `{"name":"a/a","version":"1.0","dist":{"type":"zip","url":"https://repo.example.org/a.zip"},"transport-options":{"http":{"header":[]}}}`), packages.KindComplete)
	if err != nil {
		t.Fatal(err)
	}
	plain.RestoreHTTPHeaders(pkg)
	headers = append(headers, map[string]json.RawMessage{
		"restored": json.RawMessage(phpjson.MustEncode(orEmptyArray(pkg.(*packages.Package).TransportOptions), 0)),
		"removed":  json.RawMessage(phpjson.MustEncode(get(plain.RemoveRestorableHTTPHeaders(pkg, packages.Dump(pkg)), "transport-options"), 0)),
	})
	out["headers"] = mustJSON(t, headers)
	return out
}

func orEmpty(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

func orEmptyArray(a *phpjson.Array) *phpjson.Array {
	if a == nil {
		return phpjson.NewArray()
	}
	return a
}
