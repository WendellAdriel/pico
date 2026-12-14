package composerruntime

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestConcurrentInstallsShareOneRuntime(t *testing.T) {
	dir := t.TempDir()
	const runs = 4
	results := make([]Paths, runs)
	errs := make([]error, runs)
	var wg sync.WaitGroup
	for i := range runs {
		wg.Go(func() { results[i], errs[i] = Install(dir) })
	}
	wg.Wait()
	for i := range runs {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if results[i] != results[0] {
			t.Fatalf("run %d got %+v, want %+v", i, results[i], results[0])
		}
	}
	if _, err := os.Stat(results[0].Host); err != nil {
		t.Fatal(err)
	}
	again, err := Install(dir)
	if err != nil || again != results[0] {
		t.Fatalf("a later install got %+v, %v", again, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("the store folder holds %d entries, want only the runtime", len(entries))
	}
}

// The runtime's Factory hands every project load to Pico, so plugins that call it never run Composer's.
func TestFactoryLoadsProjectsThroughPico(t *testing.T) {
	paths, err := Install(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(filepath.Join(paths.Composer, "src", "Composer", "Factory.php"))
	if err != nil {
		t.Fatal(err)
	}
	collapsed := strings.Join(strings.Fields(string(source)), " ")
	for _, want := range []string{
		"public static function createConfig(?IOInterface $io = null, ?string $cwd = null): Config\n    {\n        return \\Pico\\Bridge\\PicoFactory::createConfig($io, $cwd);\n    }",
		"public function createComposer(IOInterface $io, $localConfig = null, $disablePlugins = false, ?string $cwd = null, bool $fullLoad = true, bool $disableScripts = false)\n    {\n        return \\Pico\\Bridge\\PicoFactory::createComposer($io, $localConfig, $disablePlugins, $cwd, $fullLoad, $disableScripts);\n    }",
	} {
		if !strings.Contains(collapsed, strings.Join(strings.Fields(want), " ")) {
			t.Errorf("Factory.php lacks:\n%s", want)
		}
	}
	if strings.Contains(collapsed, "new JsonFile($config->get('home').'/config.json')") {
		t.Error("Factory.php still reads config.json itself")
	}
}

// The runtime checks installed.php before plugin loaders make InstalledVersions run it (Composer's e9fcd9bf9).
func TestRuntimeChecksInstalledPHP(t *testing.T) {
	paths, err := Install(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{
		"src/Composer/Repository/FilesystemRepository.php": `$data = self::safelyReadInstalledVersions($path);`,
		"src/Composer/Plugin/PluginManager.php":            `FilesystemRepository::primeInstalledVersionsForVendorDir($vendorDir);`,
	} {
		source, err := os.ReadFile(filepath.Join(paths.Composer, filepath.FromSlash(file)))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(source), want) {
			t.Errorf("%s lacks %s", file, want)
		}
	}
}
