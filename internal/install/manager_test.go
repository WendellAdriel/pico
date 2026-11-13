package install

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/binary"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/testphp"
	"github.com/WendellAdriel/pico/internal/ui"
)

const rootManifest = `{"name": "acme/app", "version": "1.0.0", "require": {"acme/meta": "*"}}`

type step struct {
	Op      string          `json:"op"`
	Package json.RawMessage `json:"package"`
	Initial string          `json:"initial,omitempty"`
}

func linked(version, reference string) json.RawMessage {
	return json.RawMessage(`{"name": "acme/linked", "version": "` + version + `", "dist": {"type": "path", "url": "../packages/linked", "reference": "` + reference + `"},
		"bin": ["bin/tool"], "autoload": {"psr-4": {"Acme\\Linked\\": "src/"}}, "transport-options": {"relative": true}}`)
}

var managerSteps = [][]step{
	{
		{Op: "install", Package: linked("1.0.0", "r1")},
		{Op: "install", Package: json.RawMessage(`{"name": "acme/copied", "version": "2.0.0", "dist": {"type": "path", "url": "../packages/copied", "reference": "c1"},
			"transport-options": {"symlink": false, "relative": true}}`)},
		{Op: "install", Package: json.RawMessage(`{"name": "acme/meta", "version": "1.0.0", "type": "metapackage", "require": {"acme/linked": "^1.0"}}`)},
	},
	{
		{Op: "update", Initial: "acme/linked", Package: linked("1.1.0", "r2")},
		{Op: "uninstall", Initial: "acme/copied"},
		{Op: "update", Initial: "acme/meta", Package: json.RawMessage(`{"name": "acme/meta", "version": "0.9.0", "type": "metapackage"}`)},
	},
}

// managerFixture lays out two path repositories and a project with composer.json.
func managerFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"packages/linked/bin/tool":       "#!/usr/bin/env php\n<?php echo 'tool';\n",
		"packages/linked/src/Thing.php":  "<?php\nnamespace Acme\\Linked;\nclass Thing {}\n",
		"packages/copied/README.md":      "copied\n",
		"packages/copied/tests/T.php":    "<?php\n",
		"packages/copied/.gitattributes": "/tests export-ignore\n",
		"project/composer.json":          rootManifest,
	}
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(root, "project")
}

// executeScript runs each step's operations through Composer's InstallationManager and lists vendor after it.
const executeScript = `
		chdir($input['dir']);
		putenv('COMPOSER_HOME='.$input['dir'].'/../home');
		putenv('COMPOSER_CACHE_DIR='.$input['dir'].'/../cache');
		$io = new Composer\IO\BufferIO('', Symfony\Component\Console\Output\OutputInterface::VERBOSITY_NORMAL);
		$composer = Composer\Factory::create($io, $input['dir'].'/composer.json', true);
		$manager = $composer->getInstallationManager();
		$repo = $composer->getRepositoryManager()->getLocalRepository();
		$loader = new Composer\Package\Loader\ArrayLoader(null, true);
		$results = [];
		foreach ($input['steps'] as $steps) {
			$ops = [];
			foreach ($steps as $step) {
				$initial = isset($step['initial']) ? $repo->findPackage($step['initial'], '*') : null;
				$package = isset($step['package']) ? $loader->load($step['package']) : null;
				$ops[] = match ($step['op']) {
					'install' => new Composer\DependencyResolver\Operation\InstallOperation($package),
					'update' => new Composer\DependencyResolver\Operation\UpdateOperation($initial, $package),
					'uninstall' => new Composer\DependencyResolver\Operation\UninstallOperation($initial),
				};
			}
			$manager->execute($repo, $ops, true);
			$files = [];
			$it = new RecursiveIteratorIterator(new RecursiveDirectoryIterator($input['dir'].'/vendor', FilesystemIterator::SKIP_DOTS), RecursiveIteratorIterator::SELF_FIRST);
			foreach ($it as $file) {
				$p = $file->getPathname();
				$rel = substr($p, strlen($input['dir']) + 8);
				if (preg_match('{(^|/)\.git(/|$)}', $rel)) { continue; }
				$files[$rel] = is_link($p) ? 'link '.readlink($p) : (is_dir($p) ? 'dir' : sprintf('%o %s', fileperms($p) & 0777, file_get_contents($p)));
			}
			$results[] = ['output' => $io->getOutput(), 'files' => $files];
			$io = new Composer\IO\BufferIO('', Symfony\Component\Console\Output\OutputInterface::VERBOSITY_NORMAL);
			$composer = Composer\Factory::create($io, $input['dir'].'/composer.json', true);
			$manager = $composer->getInstallationManager();
			$repo = $composer->getRepositoryManager()->getLocalRepository();
		}
		echo json_encode($results);
	`

type stepResult struct {
	Output string            `json:"output"`
	Files  map[string]string `json:"files"`
}

// Running install, update and uninstall operations must print what Composer's InstallationManager prints
// and leave the same vendor directory, installed.json and installed.php.
func TestExecuteMatchesComposer(t *testing.T) {
	composerProject, picoProject := managerFixture(t), managerFixture(t)
	var want []stepResult
	testphp.Composer(t, executeScript, map[string]any{"dir": composerProject, "steps": managerSteps}, &want)
	if len(want) != len(managerSteps) {
		t.Fatalf("Composer ran %d steps", len(want))
	}

	t.Chdir(picoProject)
	for i, steps := range managerSteps {
		var errOut bytes.Buffer
		io := &ui.IO{Err: &errOut, Verbosity: ui.Normal}
		vendor := filepath.Join(picoProject, "vendor")
		m := &Manager{IO: io, VendorDir: vendor, Cwd: picoProject, Getenv: func(string) (string, bool) { return "", false },
			Binaries: &binary.Installer{IO: io, BinDir: filepath.Join(vendor, "bin"), BinCompat: "auto", VendorDir: vendor}}
		local := localRepository(t, vendor)
		if err := m.Execute(local, operations(t, local, steps), true); err != nil {
			t.Fatal(err)
		}
		if got := errOut.String(); got != ui.Format(want[i].Output, false) {
			t.Errorf("step %d output\n got: %q\nwant: %q", i, got, want[i].Output)
		}
		expected := map[string]string{}
		for name, content := range want[i].Files {
			expected[name] = strings.ReplaceAll(content, filepath.Dir(composerProject), filepath.Dir(picoProject))
		}
		compareTrees(t, "step "+string(rune('0'+i)), vendorFiles(t, vendor), expected)
	}
}

func localRepository(t *testing.T, vendor string) *repository.InstalledFilesystem {
	t.Helper()
	decoded, err := phpjson.DecodeString(rootManifest, true)
	if err != nil {
		t.Fatal(err)
	}
	root, err := packages.Loader{LoadOptions: true}.Load(decoded.(*phpjson.Array), packages.KindRoot)
	if err != nil {
		t.Fatal(err)
	}
	local := repository.NewInstalledFilesystem(filepath.Join(vendor, "composer", "installed.json"))
	local.RootPackage = root
	return local
}

func operations(t *testing.T, local *repository.InstalledFilesystem, steps []step) []resolve.Operation {
	t.Helper()
	var ops []resolve.Operation
	for _, s := range steps {
		var initial, pkg packages.Interface
		if s.Initial != "" {
			found, err := local.FindPackage(s.Initial, nil)
			if err != nil || found == nil {
				t.Fatalf("%s is not installed: %v", s.Initial, err)
			}
			initial = found
		}
		if s.Package != nil {
			decoded, err := phpjson.DecodeString(string(s.Package), true)
			if err != nil {
				t.Fatal(err)
			}
			if pkg, err = (packages.Loader{LoadOptions: true}).Load(decoded.(*phpjson.Array), packages.KindComplete); err != nil {
				t.Fatal(err)
			}
		}
		switch s.Op {
		case "install":
			ops = append(ops, resolve.InstallOperation{Package: pkg})
		case "update":
			ops = append(ops, resolve.UpdateOperation{Initial: initial, Target: pkg})
		default:
			ops = append(ops, resolve.UninstallOperation{Package: initial})
		}
	}
	return ops
}

func vendorFiles(t *testing.T, vendor string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for rel, entry := range tree(t, vendor) {
		files[filepath.ToSlash(rel)] = entry
	}
	return files
}
