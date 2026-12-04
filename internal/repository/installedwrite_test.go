package repository

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
)

const installedFixture = `{
  "root": {"name": "acme/app", "version": "dev-main", "type": "project", "source": {"type": "git", "url": "https://example.test/app.git", "reference": "abc123"},
           "extra": {"branch-alias": {"dev-main": "2.0.x-dev"}}, "replace": {"acme/legacy": "self.version", "php-64bit": "*"}},
  "packages": [
    {"name": "zeta/lib", "version": "1.2.3", "type": "library", "installation-source": "dist",
     "dist": {"type": "zip", "url": "https://example.test/zeta.zip", "reference": "1111111111111111111111111111111111111111", "shasum": ""},
     "source": {"type": "git", "url": "https://example.test/zeta.git", "reference": "2222222222222222222222222222222222222222"},
     "require": {"php": ">=8.1"}, "provide": {"psr/log-implementation": "1.0|2.0", "ext-foo": "*"}, "autoload": {"psr-4": {"Zeta\\": "src/"}},
     "time": "2024-01-02T03:04:05+00:00", "description": "Zeta", "notification-url": "https://packagist.org/downloads/"},
    {"name": "alpha/tool", "version": "dev-master", "type": "library", "installation-source": "source",
     "source": {"type": "git", "url": "https://example.test/alpha.git", "reference": "3333333333333333333333333333333333333333"},
     "extra": {"branch-alias": {"dev-master": "1.10.x-dev"}}, "provide": {"psr/log-implementation": "self.version"}, "bin": ["bin/tool"]},
    {"name": "meta/pack", "version": "1.0.0", "type": "metapackage", "require": {"zeta/lib": "^1.2"}},
    {"name": "local/shared", "version": "dev-main", "type": "library", "installation-source": "dist",
     "dist": {"type": "path", "url": "../shared", "reference": "4444"}, "transport-options": {"relative": true}},
    {"name": "abs/where", "version": "0.1.0", "type": "custom-type", "installation-source": "dist", "dist": {"type": "zip", "url": "https://example.test/w.zip", "reference": ""}},
    {"name": "dev/only", "version": "3.0.0", "type": "library", "installation-source": "dist",
     "dist": {"type": "zip", "url": "https://example.test/d.zip", "reference": "5555"}, "replace": {"dev/old": "self.version", "acme/legacy": "^1.0"}}
  ],
  "paths": {"zeta/lib": "vendor/zeta/lib", "alpha/tool": "vendor/alpha/tool", "local/shared": "vendor/local/shared", "abs/where": "/opt/elsewhere/where", "dev/only": "vendor/dev/only"},
  "dev": ["dev/only", "meta/pack", "not/installed"]
}`

type fixedPaths map[string]any

func (p fixedPaths) InstallPath(pkg packages.Interface) (string, error) {
	path, _ := p[pkg.Name()].(string)
	return path, nil
}

// Writing the installed repository must give Composer's installed.json, installed.php and
// InstalledVersions.php byte for byte, in both dev and production mode.
func TestInstalledRepositoryWriteMatchesComposer(t *testing.T) {
	var fixture map[string]any
	decoded, err := phpjson.DecodeString(installedFixture, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := jsonUnmarshal(installedFixture, &fixture); err != nil {
		t.Fatal(err)
	}
	data := decoded.(*phpjson.Array)
	for _, devMode := range []bool{true, false} {
		composerDir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		picoDir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		var want map[string]string
		testphp.Composer(t, `
			chdir($input['dir']);
			$loader = new Composer\Package\Loader\ArrayLoader(null, true);
			$root = $loader->load($input['fixture']['root'], 'Composer\Package\RootPackage');
			$repo = new Composer\Repository\InstalledFilesystemRepository(new Composer\Json\JsonFile($input['dir'].'/vendor/composer/installed.json'), true, $root);
			foreach ($input['fixture']['packages'] as $config) {
				$package = $loader->load($config);
				if ($package instanceof Composer\Package\AliasPackage) {
					$repo->addPackage($package->getAliasOf());
				}
				$repo->addPackage($package);
			}
			$repo->setDevPackageNames($input['fixture']['dev']);
			$manager = new class($input['fixture']['paths']) extends Composer\Installer\InstallationManager {
				public function __construct(private array $paths) {}
				public function getInstallPath(Composer\Package\PackageInterface $package): ?string { return $this->paths[$package->getName()] ?? null; }
			};
			$repo->write($input['devMode'], $manager);
			$out = [];
			foreach (['installed.json', 'installed.php', 'InstalledVersions.php'] as $file) {
				$out[$file] = base64_encode(file_get_contents($input['dir'].'/vendor/composer/'.$file));
			}
			echo json_encode($out);
		`, map[string]any{"dir": composerDir, "fixture": fixture, "devMode": devMode}, &want)

		if len(want) != 3 {
			t.Fatalf("Composer wrote %d files", len(want))
		}
		root, err := packages.Loader{LoadOptions: true}.Load(child(data, "root"), packages.KindRoot)
		if err != nil {
			t.Fatal(err)
		}
		repo := NewInstalledFilesystem(filepath.Join(picoDir, "vendor", "composer", "installed.json"))
		repo.RootPackage = root
		for _, config := range child(data, "packages").Values() {
			pkg, err := packages.Loader{LoadOptions: true}.Load(config.(*phpjson.Array), packages.KindComplete)
			if err != nil {
				t.Fatal(err)
			}
			if alias, ok := pkg.(*packages.Alias); ok {
				if err := repo.AddPackage(alias.AliasOf()); err != nil {
					t.Fatal(err)
				}
			}
			if err := repo.AddPackage(pkg); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range child(data, "dev").Values() {
			repo.DevPackageNames = append(repo.DevPackageNames, name.(string))
		}
		paths := fixedPaths(fixture["paths"].(map[string]any))
		if err := repo.Write(devMode, paths, picoDir); err != nil {
			t.Fatal(err)
		}
		for file, encoded := range want {
			expected, _ := base64.StdEncoding.DecodeString(encoded)
			got, err := os.ReadFile(filepath.Join(picoDir, "vendor", "composer", file))
			if err != nil {
				t.Fatal(err)
			}
			if len(expected) == 0 || string(got) != string(expected) {
				t.Errorf("dev %v: %s differs\n got:\n%s\nwant:\n%s", devMode, file, got, expected)
			}
		}
	}
}

func child(a *phpjson.Array, key string) *phpjson.Array {
	value, _ := a.GetString(key)
	return value.(*phpjson.Array)
}

func jsonUnmarshal(data string, out any) error { return json.Unmarshal([]byte(data), out) }
