package autoload

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpruntime"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/testphp"
	"github.com/WendellAdriel/pico/internal/ui"
)

const projectManifest = `{
	"name": "acme/app",
	"version": "1.0.0",
	"require": {"php": ">=8.1", "ext-json": "*", "ext-pcntl": "*", "acme/meta": "*", "acme/legacy": "*"},
	"require-dev": {"acme/dev": "*"},
	"autoload": {
		"psr-4": {"App\\": ["src/", "lib/"]},
		"psr-0": {"Legacy_": "legacy/", "": "fallback/"},
		"classmap": ["classes/"],
		"files": ["helpers.php"],
		"exclude-from-classmap": ["classes/Excluded/", "**/Skip*.php"]
	},
	"autoload-dev": {"psr-4": {"App\\": "tests/", "Tests\\": "tests/"}, "files": ["helpers.php", "dev-helpers.php"]},
	"include-path": ["inc/"]
}`

func vendorPackage(name, extra string) string {
	return `{"name": "` + name + `", "version": "1.0.0", "version_normalized": "1.0.0.0", "install-path": "../` + name + `"` + extra + `}`
}

var installedJSON = `{"packages": [` + strings.Join([]string{
	vendorPackage("acme/a", `, "type": "library", "require": {"acme/b": "*", "ext-foo": "^1.0"}, "replace": {"acme/a-old": "*"},
		"autoload": {"psr-4": {"A\\": "src/"}, "files": ["functions.php"]}`),
	vendorPackage("acme/b", `, "require": {"php": ">=8.2", "ext-mbstring": "*", "ext-zend-opcache": "*", "ext-readline": "*"},
		"provide": {"ext-foo": "1.2.0"}, "autoload": {"psr-0": {"B_": "lib/"}, "classmap": ["res/"]}, "include-path": ["lib/"]`),
	vendorPackage("acme/legacy", `, "target-dir": "Legacy/Pkg", "autoload": {"psr-0": {"Legacy\\Pkg": ""}, "classmap": ["Res.php"]}`),
	vendorPackage("acme/meta", `, "type": "metapackage", "require": {"acme/a-old": "*"}`),
	vendorPackage("acme/dev", `, "require": {"php-64bit": ">=8.3"}, "autoload": {"psr-4": {"Dev\\": "src/"}, "files": ["dev.php"]}`),
}, ",") + `], "dev": true, "dev-package-names": ["acme/dev"]}`

var projectFiles = map[string]string{
	"composer.json":                          projectManifest,
	"src/Thing.php":                          "<?php\nnamespace App;\nclass Thing {}\n",
	"src/Wrong.php":                          "<?php\nnamespace App;\nclass Nope {}\n",
	"lib/Other.php":                          "<?php\nnamespace App;\nclass Other {}\n",
	"legacy/Legacy/Foo.php":                  "<?php\nclass Legacy_Foo {}\n",
	"fallback/Fall.php":                      "<?php\nclass Fall {}\n",
	"classes/Map.php":                        "<?php\nclass MapClass {}\n",
	"classes/Dup.php":                        "<?php\nclass Dup {}\n",
	"classes/Excluded/X.php":                 "<?php\nclass ExcludedX {}\n",
	"classes/SkipMe.php":                     "<?php\nclass SkipMe {}\n",
	"helpers.php":                            "<?php\nfunction app_helper() { return 'app'; }\n",
	"dev-helpers.php":                        "<?php\n",
	"tests/Case.php":                         "<?php\nnamespace Tests;\nclass Case_ {}\n",
	"inc/.keep":                              "",
	"vendor/composer/installed.json":         installedJSON,
	"vendor/acme/a/src/Client.php":           "<?php\nnamespace A;\nclass Client {}\n",
	"vendor/acme/a/functions.php":            "<?php\nfunction a_helper() { return 'a'; }\n",
	"vendor/acme/b/lib/B/Util.php":           "<?php\nclass B_Util {}\n",
	"vendor/acme/b/res/Dup.php":              "<?php\nclass Dup {}\n",
	"vendor/acme/b/res/Wrong.php":            "<?php\nclass ResOnly {}\n",
	"vendor/acme/legacy/Legacy/Pkg/Res.php":  "<?php\nnamespace Legacy\\Pkg;\nclass Res {}\n",
	"vendor/acme/legacy/Legacy/Pkg/Mod.php":  "<?php\nnamespace Legacy\\Pkg;\nclass Mod {}\n",
	"vendor/acme/dev/src/Tool.php":           "<?php\nnamespace Dev;\nclass Tool {}\n",
	"vendor/acme/dev/dev.php":                "<?php\n",
	"vendor/acme/a/src/Sub/SkipThis.php":     "<?php\nnamespace A\\Sub;\nclass SkipThis {}\n",
	"vendor/acme/legacy/Legacy/Pkg/Extra.ph": "<?php\nclass NotScanned {}\n",
}

type dumpCase struct {
	Dev            *bool  `json:"dev"`
	Optimize       bool   `json:"optimize"`
	Authoritative  bool   `json:"authoritative"`
	Apcu           bool   `json:"apcu"`
	ApcuPrefix     string `json:"apcuPrefix,omitempty"`
	Suffix         string `json:"suffix"`
	PlatformCheck  any    `json:"platformCheck"`
	IgnorePlatform bool   `json:"ignorePlatform"`
	Strict         bool   `json:"strict"`
	Prepend        bool   `json:"prepend"`
	IncludePath    bool   `json:"includePath"`
}

func ptr[T any](v T) *T { return &v }

var dumpCases = []dumpCase{
	{Dev: ptr(true), Suffix: "First", PlatformCheck: true, Prepend: true},
	{Dev: ptr(false), Optimize: true, PlatformCheck: "php-only", Prepend: true},
	{Dev: ptr(true), Authoritative: true, Apcu: true, ApcuPrefix: "pfx", Strict: true, Suffix: "Third", PlatformCheck: false, IncludePath: true},
	{Optimize: true, IgnorePlatform: true, Suffix: "Fourth", PlatformCheck: true, Prepend: true},
}

const dumpScript = `
	chdir($input['dir']);
	putenv('COMPOSER_HOME='.$input['dir'].'/../home');
	$results = [];
	foreach ($input['cases'] as $case) {
		$io = new Composer\IO\BufferIO('', Symfony\Component\Console\Output\OutputInterface::VERBOSITY_NORMAL);
		$composer = Composer\Factory::create($io, $input['dir'].'/composer.json', true);
		$config = $composer->getConfig();
		$config->merge(['config' => ['platform-check' => $case['platformCheck'], 'prepend-autoloader' => $case['prepend'], 'use-include-path' => $case['includePath']]]);
		$generator = $composer->getAutoloadGenerator();
		$generator->setRunScripts(false);
		if ($case['dev'] !== null) { $generator->setDevMode($case['dev']); }
		$generator->setClassMapAuthoritative($case['authoritative']);
		$generator->setApcu($case['apcu'], $case['apcuPrefix'] ?? null);
		$generator->setPlatformRequirementFilter($case['ignorePlatform']
			? Composer\Filter\PlatformRequirementFilter\PlatformRequirementFilterFactory::ignoreAll()
			: Composer\Filter\PlatformRequirementFilter\PlatformRequirementFilterFactory::ignoreNothing());
		$generator->dump($config, $composer->getRepositoryManager()->getLocalRepository(), $composer->getPackage(),
			$composer->getInstallationManager(), 'composer', $case['optimize'], $case['suffix'], null, $case['strict']);
		$files = [];
		$vendor = $input['dir'].'/'.$input['vendor'];
		foreach (glob($vendor.'/composer/*') as $file) { $files['composer/'.basename($file)] = file_get_contents($file); }
		$files['autoload.php'] = file_get_contents($vendor.'/autoload.php');
		$results[] = ['output' => $io->getOutput(), 'files' => $files];
	}
	echo json_encode($results);
`

type dumpResult struct {
	Output string            `json:"output"`
	Files  map[string]string `json:"files"`
}

func writeProject(t *testing.T) string {
	t.Helper()
	return writeProjectWith(t, projectFiles)
}

func writeProjectWith(t *testing.T, files map[string]string) string {
	t.Helper()
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(tmp, "project")
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

type vendorPaths string

func (v vendorPaths) InstallPath(pkg packages.Interface) (string, error) {
	if pkg.Data().PackageType() == "metapackage" {
		return "", nil
	}
	path := string(v) + "/" + pkg.PrettyName()
	if target := pkg.Data().CleanTargetDir(); target != nil && *target != "" {
		path += "/" + *target
	}
	return path, nil
}

// Dumping the autoloader must write the same files and warnings as Composer's AutoloadGenerator for dev
// and no-dev installs, optimized and authoritative class maps, APCu, platform checks and target-dir.
func TestDumpMatchesComposer(t *testing.T) {
	compareDumps(t, projectFiles, "vendor", dumpCases)
}

// With vendor-dir outside the project, paths into the project are written relative to $baseDir and
// paths into vendor relative to $vendorDir, as Composer writes them.
func TestDumpWithRelocatedVendorMatchesComposer(t *testing.T) {
	files := map[string]string{}
	for name, content := range projectFiles {
		if rest, ok := strings.CutPrefix(name, "vendor/"); ok {
			name = "../libs/" + rest
		}
		files[name] = content
	}
	files["composer.json"] = strings.Replace(projectManifest, `"include-path"`, `"config": {"vendor-dir": "../libs"},
	"include-path"`, 1)
	compareDumps(t, files, "../libs", dumpCases[:2])
}

func compareDumps(t *testing.T, files map[string]string, vendorDir string, cases []dumpCase) {
	t.Helper()
	composerProject, picoProject := writeProjectWith(t, files), writeProjectWith(t, files)
	var want []dumpResult
	testphp.Composer(t, dumpScript, map[string]any{"dir": composerProject, "cases": cases, "vendor": vendorDir}, &want)
	if len(want) != len(cases) {
		t.Fatalf("Composer ran %d cases", len(want))
	}

	t.Chdir(picoProject)
	manifest, err := phpjson.DecodeString(files["composer.json"], true)
	if err != nil {
		t.Fatal(err)
	}
	root, err := packages.Loader{LoadOptions: true}.Load(manifest.(*phpjson.Array), packages.KindRoot)
	if err != nil {
		t.Fatal(err)
	}
	vendor := filepath.Clean(filepath.Join(picoProject, vendorDir))
	for i, c := range cases {
		var errOut bytes.Buffer
		local := repository.NewInstalledFilesystem(filepath.Join(vendor, "composer", "installed.json"))
		opts := Options{VendorDir: vendor, Cwd: picoProject, DevMode: c.Dev, Optimize: c.Optimize, ClassMapAuthoritative: c.Authoritative,
			Apcu: c.Apcu, UseIncludePath: c.IncludePath, PrependAutoloader: c.Prepend, Suffix: c.Suffix, PlatformCheck: c.PlatformCheck,
			PlatformFilter: platform.IgnoreNothing(), StrictAmbiguous: c.Strict}
		if c.ApcuPrefix != "" {
			opts.ApcuPrefix = &c.ApcuPrefix
		}
		if c.IgnorePlatform {
			opts.PlatformFilter = platform.IgnoreAll()
		}
		if _, err := Dump(&ui.IO{Err: &errOut, Verbosity: ui.Normal}, local, root, vendorPaths(vendor), opts); err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		replace := func(s string) string {
			return strings.ReplaceAll(s, filepath.Dir(composerProject), filepath.Dir(picoProject))
		}
		if got := errOut.String(); got != ui.Format(replace(want[i].Output), false) {
			t.Errorf("case %d output\n got: %q\nwant: %q", i, got, replace(want[i].Output))
		}
		got := generatedFiles(t, vendor)
		for name := range union(got, want[i].Files) {
			if name == "composer/installed.json" {
				continue
			}
			if expected := replace(want[i].Files[name]); got[name] != expected {
				t.Errorf("case %d: %s differs\n got: %s\nwant: %s", i, name, got[name], expected)
			}
		}
	}
}

func generatedFiles(t *testing.T, vendor string) map[string]string {
	t.Helper()
	files := map[string]string{}
	entries, err := os.ReadDir(filepath.Join(vendor, "composer"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Type()&fs.ModeType != 0 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(vendor, "composer", entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files["composer/"+entry.Name()] = string(data)
	}
	data, err := os.ReadFile(filepath.Join(vendor, "autoload.php"))
	if err != nil {
		t.Fatal(err)
	}
	files["autoload.php"] = string(data)
	return files
}

func union(a, b map[string]string) map[string]bool {
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	return keys
}

// loadScript requires the dumped autoloader and reports which classes and functions it can load.
const loadScript = `require 'vendor/autoload.php';
$classes = ['App\Thing', 'App\Other', 'App\Nope', 'Legacy_Foo', 'Fall', 'MapClass', 'Dup', 'ExcludedX', 'A\Client', 'B_Util',
	'Legacy\Pkg\Mod', 'Legacy\Pkg\Res', 'Dev\Tool', 'ResOnly', 'Composer\InstalledVersions'];
$out = [];
foreach ($classes as $class) { $out[] = $class.'='.(class_exists($class) ? 'yes' : 'no'); }
$out[] = 'app_helper='.(function_exists('app_helper') ? app_helper() : 'no');
$out[] = 'a_helper='.(function_exists('a_helper') ? a_helper() : 'no');
echo implode("\n", $out);
`

// PHP must load the project's and the packages' classes and files through the dumped autoloader, from
// PSR-4, PSR-0 with fallback and target-dir, the class map, and in authoritative mode only the class map.
func TestDumpedAutoloaderLoadsClasses(t *testing.T) {
	cases := []struct {
		name string
		opts Options
		want string
	}{
		{"dev", Options{DevMode: ptr(true), Suffix: "Dev"}, "App\\Thing=yes App\\Other=yes App\\Nope=no Legacy_Foo=yes Fall=yes MapClass=yes Dup=yes ExcludedX=no " +
			"A\\Client=yes B_Util=yes Legacy\\Pkg\\Mod=yes Legacy\\Pkg\\Res=yes Dev\\Tool=yes ResOnly=yes Composer\\InstalledVersions=yes app_helper=app a_helper=a"},
		{"authoritative", Options{DevMode: ptr(false), ClassMapAuthoritative: true, Suffix: "Auth"}, "App\\Thing=yes App\\Other=yes App\\Nope=no Legacy_Foo=yes Fall=yes MapClass=yes Dup=yes ExcludedX=no " +
			"A\\Client=yes B_Util=yes Legacy\\Pkg\\Mod=yes Legacy\\Pkg\\Res=yes Dev\\Tool=no ResOnly=yes Composer\\InstalledVersions=yes app_helper=app a_helper=a"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			project := writeProject(t)
			t.Chdir(project)
			manifest, err := phpjson.DecodeString(projectManifest, true)
			if err != nil {
				t.Fatal(err)
			}
			root, err := packages.Loader{LoadOptions: true}.Load(manifest.(*phpjson.Array), packages.KindRoot)
			if err != nil {
				t.Fatal(err)
			}
			vendor := filepath.Join(project, "vendor")
			if err := os.WriteFile(filepath.Join(vendor, "composer", "InstalledVersions.php"), phpruntime.InstalledVersions, 0o644); err != nil {
				t.Fatal(err)
			}
			opts := c.opts
			opts.VendorDir, opts.Cwd, opts.PlatformCheck, opts.PrependAutoloader = vendor, project, false, true
			local := repository.NewInstalledFilesystem(filepath.Join(vendor, "composer", "installed.json"))
			if _, err := Dump(&ui.IO{Err: &bytes.Buffer{}, Verbosity: ui.Normal}, local, root, vendorPaths(vendor), opts); err != nil {
				t.Fatal(err)
			}
			out, err := exec.CommandContext(t.Context(), testphp.Binary(), "-r", loadScript).CombinedOutput() // #nosec G204 -- PHP from the test environment.
			if err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			if got := strings.ReplaceAll(string(out), "\n", " "); got != c.want {
				t.Errorf("loaded\n got: %s\nwant: %s", got, c.want)
			}
		})
	}
}
