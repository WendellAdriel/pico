package autoload

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WendellAdriel/pico/internal/classmap"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/testphp"
	"github.com/WendellAdriel/pico/internal/ui"
)

const corpusScript = `
	chdir($input['dir']);
	$io = new Composer\IO\BufferIO('', Symfony\Component\Console\Output\OutputInterface::VERBOSITY_NORMAL);
	$composer = Composer\Factory::create($io, $input['dir'].'/composer.json', true);
	$generator = $composer->getAutoloadGenerator();
	$generator->setRunScripts(false);
	$start = microtime(true);
	$generator->dump($composer->getConfig(), $composer->getRepositoryManager()->getLocalRepository(), $composer->getPackage(),
		$composer->getInstallationManager(), 'composer', true, 'Corpus');
	echo json_encode(['output' => $io->getOutput(), 'ms' => (microtime(true) - $start) * 1000]);
`

// PICO_AUTOLOAD_PROJECTS lists installed projects, separated by the path list separator, to dump with
// --optimize through Composer and Pico in copies of each, comparing every generated file.
func TestDumpMatchesComposerOnProjects(t *testing.T) {
	projects := os.Getenv("PICO_AUTOLOAD_PROJECTS")
	if projects == "" {
		t.Skip("set PICO_AUTOLOAD_PROJECTS to compare dumps of real projects")
	}
	for _, source := range filepath.SplitList(projects) {
		t.Run(filepath.Base(source), func(t *testing.T) {
			composerCopy, picoCopy := copyProject(t, source), copyProject(t, source)
			var want struct {
				Output string  `json:"output"`
				Ms     float64 `json:"ms"`
			}
			testphp.Composer(t, corpusScript, map[string]any{"dir": composerCopy}, &want)

			t.Chdir(picoCopy)
			manifest, err := (&jsonfile.File{Path: filepath.Join(picoCopy, "composer.json")}).Read()
			if err != nil {
				t.Fatal(err)
			}
			root, err := packages.RootLoader{Env: func(string) (string, bool) { return "", false }}.Load(manifest.(*phpjson.Array))
			if err != nil {
				t.Fatal(err)
			}
			vendor := filepath.Join(picoCopy, "vendor")
			cache := filepath.Join(t.TempDir(), "classmap.json")
			for _, run := range []string{"cold", "warm"} {
				var errOut bytes.Buffer
				local := repository.NewInstalledFilesystem(filepath.Join(vendor, "composer", "installed.json"))
				start := time.Now()
				_, err := Dump(&ui.IO{Err: &errOut, Verbosity: ui.Normal}, local, root, vendorPaths(vendor), Options{VendorDir: vendor, Cwd: picoCopy,
					Optimize: true, Suffix: "Corpus", PlatformCheck: "php-only", PrependAutoloader: true, PlatformFilter: platform.IgnoreNothing(),
					Cache: classmap.OpenCache(cache)})
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("%s dump: Pico %v, Composer %.0f ms", run, time.Since(start).Round(time.Millisecond), want.Ms)
				if got, expected := errOut.String(), ui.Format(strings.ReplaceAll(want.Output, composerCopy, picoCopy), false); got != expected {
					t.Errorf("output\n got: %q\nwant: %q", got, expected)
				}
			}
			got, expected := generatedFiles(t, vendor), generatedFiles(t, filepath.Join(composerCopy, "vendor"))
			defer func() {
				local := repository.NewInstalledFilesystem(filepath.Join(vendor, "composer", "installed.json"))
				start := time.Now()
				if _, err := Dump(&ui.IO{Err: &bytes.Buffer{}, Verbosity: ui.Normal}, local, root, vendorPaths(vendor), Options{VendorDir: vendor,
					Cwd: picoCopy, Suffix: "Corpus", PlatformCheck: "php-only", PrependAutoloader: true, PlatformFilter: platform.IgnoreNothing(),
					Cache: classmap.OpenCache(cache)}); err != nil {
					t.Fatal(err)
				}
				t.Logf("dump without --optimize: Pico %v", time.Since(start).Round(time.Millisecond))
			}()
			for name := range union(got, expected) {
				if name != "composer/installed.json" && got[name] != expected[name] {
					t.Errorf("%s differs", name)
				}
			}
		})
	}
}

// copyProject copies source into a temporary directory, named with symlinks resolved as PHP's getcwd() and
// Pico's working directory name it, such as /private/var/folders on macOS.
func copyProject(t *testing.T, source string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, filepath.Base(source))
	if out, err := exec.CommandContext(t.Context(), "cp", "-a", source, target).CombinedOutput(); err != nil { // #nosec G204 G702 -- a project the test environment names.
		t.Fatalf("%v: %s", err, out)
	}
	return target
}
