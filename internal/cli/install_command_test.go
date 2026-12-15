package cli

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/lock"
)

// installProject writes a project that locks one zipped package, acme/lib, and runs Pico in it.
func installProject(t *testing.T, manifest map[string]any, libType string) string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	f, err := w.Create("src/Thing.php")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte("<?php\nnamespace Acme\\Lib;\nclass Thing {}\n"))
	if f, err = w.Create("composer.json"); err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte(`{"name": "acme/lib", "type": "` + libType + `", "autoload": {"psr-4": {"Acme\\Lib\\": "src/"}}}`))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "dist", "lib.zip"), archive.Bytes())

	lib := map[string]any{"name": "acme/lib", "version": "1.0.0", "type": libType, "dist": map[string]any{"type": "zip", "url": "dist/lib.zip"},
		"autoload": map[string]any{"psr-4": map[string]any{"Acme\\Lib\\": "src/"}}}
	if libType == "composer-plugin" {
		lib["extra"] = map[string]any{"class": "Acme\\Lib\\Thing"}
		lib["require"] = map[string]any{"composer-plugin-api": "^2.0"}
	}
	project := map[string]any{
		"name":         "acme/app",
		"version":      "1.0.0",
		"repositories": []any{map[string]any{"packagist.org": false}, map[string]any{"type": "package", "package": []any{lib}}},
		"require":      map[string]any{"acme/lib": "^1.0"},
	}
	for key, value := range manifest {
		project[key] = value
	}
	composerJSON, err := json.MarshalIndent(project, "", "    ")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "composer.json"), composerJSON)
	hash, err := lock.ContentHash(composerJSON)
	if err != nil {
		t.Fatal(err)
	}
	composerLock, err := json.MarshalIndent(map[string]any{
		"content-hash": hash, "packages": []any{lib}, "packages-dev": []any{}, "aliases": []any{},
		"minimum-stability": "stable", "stability-flags": map[string]any{}, "prefer-stable": false, "prefer-lowest": false,
		"platform": map[string]any{}, "platform-dev": map[string]any{}, "plugin-api-version": "2.6.0",
	}, "", "    ")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "composer.lock"), append(composerLock, '\n'))
	return dir
}

// A package without files, such as a metapackage from an inline package repository, installs from pico.lock
// alone: its entry comes from the repository, since it has no composer.json to read.
func TestPicoLockInstallsAFilelessPackage(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeFile(t, filepath.Join(dir, "composer.json"), []byte(`{"name": "acme/app", "version": "1.0.0",
		"repositories": [{"packagist.org": false}, {"type": "package", "package": {"name": "acme/meta", "version": "1.0.0", "type": "metapackage"}}],
		"require": {"acme/meta": "1.0.0"}}`))
	if r := runApp(t, []string{"update"}, inDir(dir)); r.code != 0 {
		t.Fatalf("update: code %d\n%s", r.code, r.stderr)
	}
	if err := os.RemoveAll(filepath.Join(dir, "vendor")); err != nil {
		t.Fatal(err)
	}
	r := runApp(t, []string{"install"}, inDir(dir))
	installed := string(readTestFile(t, filepath.Join(dir, "vendor", "composer", "installed.json")))
	if r.code != 0 || !strings.Contains(oneLine(installed), `"type": "metapackage"`) {
		t.Fatalf("install: code %d\n%s\n%s", r.code, r.stderr, installed)
	}
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil { // #nosec G703 -- tests write into their own temp dirs.
		t.Fatal(err)
	}
}

func inDir(dir string) runOption {
	return func(e *Env, vars map[string]string) {
		e.Getwd = func() (string, error) { return dir, nil }
		vars["PICO_STORE_DIR"] = filepath.Join(dir, "..", filepath.Base(dir)+"-store")
		vars["COMPOSER_CACHE_DIR"] = filepath.Join(dir, "..", filepath.Base(dir)+"-cache")
	}
}

// The first install imports composer.lock into pico.lock, fills in the integrity of what it stored, and
// leaves composer.lock untouched (decision 0002).
func TestInstallImportsTheLockAndFillsIntegrity(t *testing.T) {
	dir := installProject(t, nil, "library")
	before, _ := os.ReadFile(filepath.Join(dir, "composer.lock"))
	r := runApp(t, []string{"install"}, inDir(dir))
	if r.code != 0 {
		t.Fatalf("code %d\n%s", r.code, r.stderr)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "composer.lock"))
	if !bytes.Equal(before, after) {
		t.Error("install changed composer.lock")
	}
	data, err := os.ReadFile(filepath.Join(dir, "pico.lock"))
	if err != nil {
		t.Fatal(err)
	}
	picoLock, err := lock.ParsePicoLock(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(picoLock.Packages) != 1 || !strings.HasPrefix(picoLock.Packages[0].Integrity, "sha256-") {
		t.Fatalf("pico.lock packages %+v", picoLock.Packages)
	}
	if settings, _ := os.ReadFile(filepath.Join(dir, "pico.config.yaml")); !strings.Contains(string(settings), "\ncomposer-lock: true\n") {
		t.Errorf("pico.config.yaml is %q", settings)
	}
	var index lock.Index
	indexData, err := os.ReadFile(filepath.Join(dir, "vendor", ".pico", "index.json"))
	if err != nil || json.Unmarshal(indexData, &index) != nil {
		t.Fatalf("index: %v %s", err, indexData)
	}
	if !index.Fresh(data) || index.Packages[0].Content != picoLock.Packages[0].Integrity {
		t.Errorf("index %+v does not match pico.lock", index)
	}

	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 || !strings.Contains(r.stderr, "Nothing to install, update or remove") {
		t.Fatalf("second install: code %d\n%s", r.code, r.stderr)
	}
	again, _ := os.ReadFile(filepath.Join(dir, "pico.lock"))
	if !bytes.Equal(data, again) {
		t.Errorf("a no-op install rewrote pico.lock:\n%s\n%s", data, again)
	}
}

// Without a current composer.lock, install rebuilds the lock data from pico.lock and each package's own
// composer.json, and generates the same autoloader (Phase 9 kickoff decision 3).
func TestInstallFromPicoLockAlone(t *testing.T) {
	dir := installProject(t, nil, "library")
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	autoloaders := []string{"autoload_psr4.php", "autoload_static.php", "autoload_classmap.php", "installed.php"}
	want := map[string][]byte{}
	for _, name := range autoloaders {
		want[name] = readTestFile(t, filepath.Join(dir, "vendor", "composer", name))
	}
	writeFile(t, filepath.Join(dir, "pico.config.yaml"), []byte("composer-lock: false\n"))
	for _, path := range []string{"vendor", "composer.lock"} {
		if err := os.RemoveAll(filepath.Join(dir, path)); err != nil {
			t.Fatal(err)
		}
	}
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install from pico.lock: code %d\n%s", r.code, r.stderr)
	}
	for _, name := range autoloaders {
		if got := readTestFile(t, filepath.Join(dir, "vendor", "composer", name)); !bytes.Equal(got, want[name]) {
			t.Errorf("%s differs:\n%s\nwant:\n%s", name, got, want[name])
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "composer.lock")); err == nil {
		t.Error("composer.lock was written with lock.composer-lock off")
	}
}

// With lock.composer-lock on, an install rebuilds a deleted composer.lock once it succeeds. Frozen and
// dry runs leave it missing without failing (Phase 9 kickoff decision 3).
func TestInstallRebuildsAMissingComposerLock(t *testing.T) {
	dir := installProject(t, nil, "library")
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	composerLock := filepath.Join(dir, "composer.lock")
	if err := os.Remove(composerLock); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"install", "--frozen"}, {"install", "--dry-run"}} {
		if r := runApp(t, args, inDir(dir)); r.code != 0 {
			t.Fatalf("%v: code %d\n%s", args, r.code, r.stderr)
		}
		if _, err := os.Stat(composerLock); err == nil {
			t.Fatalf("%v wrote composer.lock", args)
		}
	}
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	if _, err := os.Stat(composerLock); err != nil {
		t.Fatalf("composer.lock was not rebuilt: %v", err)
	}
	if r := runApp(t, []string{"install", "--frozen"}, inDir(dir)); r.code != 0 {
		t.Fatalf("pico.lock does not record the rebuilt composer.lock: code %d\n%s", r.code, r.stderr)
	}
}

// notify-on-install posts each installed package to its notification-url, as Composer does, from the
// install's own process or from a detached one.
func TestInstallNotifiesInstalls(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name     string
		enabled  bool
		detached bool
		// debug runs with -vvv, which sends in process so the requests print as Composer prints them.
		debug bool
	}{{"in process", true, false, false}, {"detached", true, true, false}, {"disabled", false, true, false}, {"debug", true, true, true}} {
		t.Run(c.name, func(t *testing.T) {
			received := make(chan string, 4)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				received <- r.Method + " " + r.Header.Get("Content-Type") + " " + string(body)
			}))
			defer server.Close()
			dir := installProject(t, map[string]any{"config": map[string]any{"notify-on-install": c.enabled, "secure-http": false}}, "library")
			composerLock := filepath.Join(dir, "composer.lock")
			data := bytes.Replace(readTestFile(t, composerLock), []byte(`"name": "acme/lib",`),
				[]byte(`"name": "acme/lib", "notification-url": "`+server.URL+`/downloads/",`), 1)
			writeFile(t, composerLock, data)
			detach := func(e *Env, _ map[string]string) {
				e.DetachNotifications, e.Executable = c.detached, executable
			}
			args := []string{"install"}
			if c.debug {
				args = append(args, "-vvv")
			}
			r := runApp(t, args, inDir(dir), detach)
			if r.code != 0 {
				t.Fatalf("install: code %d\n%s", r.code, r.stderr)
			}
			if c.debug && !strings.Contains(r.stderr, "Downloading "+server.URL+"/downloads/") {
				t.Errorf("-vvv did not print the notification request:\n%s", r.stderr)
			}
			want := `POST application/json {"downloads":[{"name":"acme/lib","version":"1.0.0.0"}]}`
			wait := 500 * time.Millisecond
			if c.enabled {
				wait = 10 * time.Second
			}
			select {
			case request := <-received:
				if !c.enabled || request != want {
					t.Errorf("notify-on-install %v sent %q", c.enabled, request)
				}
			case <-time.After(wait):
				if c.enabled {
					t.Error("no notification arrived")
				}
			}
		})
	}
}

// When pico.lock or composer.lock cannot be written after the packages are installed, install fails and
// the next run finishes the job: composer.lock is imported again, or rebuilt again, and nothing reinstalls.
func TestInstallRecoversFromAFailedLockWrite(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("needs a directory the test cannot write to")
	}
	for _, failing := range []string{"pico.lock", "composer.lock"} {
		t.Run(failing, func(t *testing.T) {
			vendor := t.TempDir()
			dir := installProject(t, map[string]any{"config": map[string]any{"vendor-dir": vendor}}, "library")
			composerLock := filepath.Join(dir, "composer.lock")
			if failing == "composer.lock" {
				if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
					t.Fatalf("install: code %d\n%s", r.code, r.stderr)
				}
				if err := os.Remove(composerLock); err != nil {
					t.Fatal(err)
				}
			}
			// The project directory turns read-only, so only the lock files fail to be written.
			if err := os.Chmod(dir, 0o555); err != nil {
				t.Fatal(err)
			}
			r := runApp(t, []string{"install"}, inDir(dir))
			if err := os.Chmod(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if r.code == 0 {
				t.Fatalf("install into a read-only project succeeded\n%s", r.stderr)
			}
			if _, err := os.Stat(filepath.Join(vendor, "acme", "lib", "src", "Thing.php")); err != nil {
				t.Fatalf("the packages were not installed: %v\n%s", err, r.stderr)
			}
			if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 || !strings.Contains(r.stderr, "Nothing to install, update or remove") {
				t.Fatalf("install after the failure: code %d\n%s", r.code, r.stderr)
			}
			if _, err := os.Stat(composerLock); err != nil {
				t.Fatalf("composer.lock is missing: %v", err)
			}
			if r := runApp(t, []string{"install", "--frozen"}, inDir(dir)); r.code != 0 {
				t.Fatalf("the lock files do not agree: code %d\n%s", r.code, r.stderr)
			}
		})
	}
}

// Install keeps Composer's messages for misused arguments and deprecated options.
func TestInstallMisuseMessages(t *testing.T) {
	tests := []struct {
		args    []string
		code    int
		message string
	}{
		{[]string{"acme/lib"}, 1, `Invalid argument acme/lib. Use "pico require acme/lib" instead to add packages to your composer.json.`},
		{[]string{"--no-install"}, 1, `Invalid option "--no-install". Use "pico update --no-install" instead if you are trying to update the composer.lock file.`},
		{[]string{"--dev"}, 0, `You are using the deprecated option "--dev". It has no effect and will be removed in a future version.`},
		{[]string{"--no-suggest"}, 0, `You are using the deprecated option "--no-suggest". It has no effect and will be removed in a future version.`},
	}
	for _, test := range tests {
		dir := installProject(t, nil, "library")
		r := runApp(t, append([]string{"install"}, test.args...), inDir(dir))
		if r.code != test.code || !strings.Contains(oneLine(r.stderr), test.message) {
			t.Errorf("%v: code %d\n%s", test.args, r.code, r.stderr)
		}
	}
}

// The environment turns on options as Composer's BaseCommand does.
func TestInstallReadsOptionsFromTheEnvironment(t *testing.T) {
	dir := installProject(t, nil, "library")
	r := runApp(t, []string{"install"}, inDir(dir), withEnv("COMPOSER_NO_DEV", "1"), withEnv("COMPOSER_IGNORE_PLATFORM_REQ", "php,ext-foo"))
	if r.code != 0 {
		t.Fatalf("code %d\n%s", r.code, r.stderr)
	}
	for _, want := range []string{
		"COMPOSER_IGNORE_PLATFORM_REQ is set to ignore php,ext-foo. You may experience unexpected errors.",
		"Installing dependencies from lock file\n",
	} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, r.stderr)
		}
	}
}

// A plugin allow-plugins doesn't list stops a noninteractive install when it is about to be installed.
// --no-plugins, or a plugin allow-plugins disables, lets it go on.
func TestInstallBlocksUntrustedPlugins(t *testing.T) {
	tests := []struct {
		name     string
		manifest map[string]any
		libType  string
		args     []string
		message  string
	}{
		{"plugin", nil, "composer-plugin", nil, "acme/lib contains a Composer plugin which is blocked by your allow-plugins config"},
		{"no plugins", nil, "composer-plugin", []string{"--no-plugins"}, ""},
		{"disabled plugin", map[string]any{"config": map[string]any{"allow-plugins": map[string]any{"acme/*": false}}}, "composer-plugin", nil, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := installProject(t, test.manifest, test.libType)
			r := runApp(t, append([]string{"install"}, test.args...), inDir(dir))
			if test.message == "" {
				if r.code != 0 {
					t.Fatalf("code %d\n%s", r.code, r.stderr)
				}
				return
			}
			if r.code != 1 || !strings.Contains(oneLine(r.stderr), test.message) {
				t.Fatalf("code %d\n%s", r.code, r.stderr)
			}
		})
	}
}

// A plugin change Pico cannot sync to Go fails the command and names the plugin, so no setter is a silent
// no-op (Phase 11 kickoff decision 2).
func TestInstallRejectsUnsupportedPluginChanges(t *testing.T) {
	dir := installProject(t, map[string]any{"config": map[string]any{"allow-plugins": map[string]any{"acme/lib": true}}}, "composer-plugin")
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	f, err := w.Create("src/Thing.php")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte(`<?php
namespace Acme\Lib;
class Thing implements \Composer\Plugin\PluginInterface {
    public function activate(\Composer\Composer $composer, \Composer\IO\IOInterface $io) {
        $composer->setDownloadManager(new \Composer\Downloader\DownloadManager($io));
    }
    public function deactivate(\Composer\Composer $composer, \Composer\IO\IOInterface $io) {}
    public function uninstall(\Composer\Composer $composer, \Composer\IO\IOInterface $io) {}
}
`))
	// A second entry keeps the archive from collapsing into src/.
	if _, err = w.Create("README"); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "dist", "lib.zip"), archive.Bytes())

	r := runApp(t, []string{"install"}, inDir(dir))
	if r.code != 1 || !strings.Contains(oneLine(r.stderr), "The acme/lib plugin replaced the download manager. Pico cannot apply this change.") {
		t.Fatalf("code %d\n%s", r.code, r.stderr)
	}
}

// A frozen install never writes the lock files. It exits 4 when the lock is missing, out of date, or
// would need writing, and leaves missing integrity values missing (Phase 9 kickoff decisions 2 and 5).
func TestFrozenInstall(t *testing.T) {
	dir := installProject(t, nil, "library")
	paths := lock.ProjectPaths(filepath.Join(dir, "composer.json"), "")
	if r := runApp(t, []string{"install", "--frozen"}, inDir(dir)); r.code != 4 || !strings.Contains(oneLine(r.stderr), "there is no pico.lock yet") {
		t.Fatalf("frozen import: code %d\n%s", r.code, r.stderr)
	}
	for _, path := range []string{"vendor", "pico.lock"} {
		if _, err := os.Stat(filepath.Join(dir, path)); err == nil {
			t.Errorf("a failed frozen install wrote %s", path)
		}
	}

	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	picoLock, err := lock.ParsePicoLock(readTestFile(t, paths.PicoLock))
	if err != nil {
		t.Fatal(err)
	}
	picoLock.Packages[0].Integrity = ""
	if err := lock.SavePicoLock(paths, picoLock, true); err != nil {
		t.Fatal(err)
	}
	withoutIntegrity := readTestFile(t, paths.PicoLock)
	if err := os.RemoveAll(filepath.Join(dir, "vendor")); err != nil {
		t.Fatal(err)
	}
	if r := runApp(t, []string{"install", "--frozen"}, inDir(dir)); r.code != 0 {
		t.Fatalf("frozen install: code %d\n%s", r.code, r.stderr)
	}
	if !bytes.Equal(withoutIntegrity, readTestFile(t, paths.PicoLock)) {
		t.Error("a frozen install filled in the integrity")
	}

	writeFile(t, paths.Composer, bytes.Replace(readTestFile(t, paths.Composer), []byte(`"^1.0"`), []byte(`"^1.0.0"`), 1))
	if r := runApp(t, []string{"install", "--frozen"}, inDir(dir)); r.code != 4 || !strings.Contains(oneLine(r.stderr), "not up to date with composer.json") {
		t.Fatalf("stale frozen install: code %d\n%s", r.code, r.stderr)
	}
}

// An install that finds vendor complete fills a missing integrity only from the locked download: a dist
// that changed without a new version is not reinstalled, so its installed files are another download.
func TestInstallKeepsIntegrityEmptyForAChangedDist(t *testing.T) {
	dir := installProject(t, nil, "library")
	paths := lock.ProjectPaths(filepath.Join(dir, "composer.json"), "")
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	picoLock, err := lock.ParsePicoLock(readTestFile(t, paths.PicoLock))
	if err != nil {
		t.Fatal(err)
	}
	picoLock.Packages[0].Integrity = ""
	picoLock.Packages[0].Dist.URL = "dist/elsewhere.zip"
	if err := lock.SavePicoLock(paths, picoLock, true); err != nil {
		t.Fatal(err)
	}
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("second install: code %d\n%s", r.code, r.stderr)
	}
	after, err := lock.ParsePicoLock(readTestFile(t, paths.PicoLock))
	if err != nil {
		t.Fatal(err)
	}
	if got := after.Packages[0].Integrity; got != "" {
		t.Errorf("integrity of the changed dist was filled from the installed download: %s", got)
	}
}

// A download whose content differs from the integrity pico.lock records stops the install.
func TestInstallRejectsAnIntegrityMismatch(t *testing.T) {
	dir := installProject(t, nil, "library")
	paths := lock.ProjectPaths(filepath.Join(dir, "composer.json"), "")
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	picoLock, err := lock.ParsePicoLock(readTestFile(t, paths.PicoLock))
	if err != nil {
		t.Fatal(err)
	}
	picoLock.Packages[0].Integrity = "sha256-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	if err := lock.SavePicoLock(paths, picoLock, true); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"vendor", filepath.Join("..", filepath.Base(dir)+"-store")} {
		if err := os.RemoveAll(filepath.Join(dir, path)); err != nil {
			t.Fatal(err)
		}
	}
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code == 0 || !strings.Contains(r.stderr, "acme/lib") {
		t.Fatalf("code %d\n%s", r.code, r.stderr)
	}
}

func readTestFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- a test project.
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// oneLine joins error text wrapped inside a box so a message can be matched whole.
func oneLine(text string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(text, "│", " ")), " ")
}

// With PICO_STORE_MODE=hardlink, projects share the store's files. A write through one project's link
// is caught before another project links the file: the store fetches the package again.
func TestHardlinkInstallRefetchesAFileChangedThroughAProject(t *testing.T) {
	shared := filepath.Join(t.TempDir(), "store")
	hardlinks := func(e *Env, vars map[string]string) {
		vars["PICO_STORE_DIR"] = shared
		vars["PICO_STORE_MODE"] = "hardlink"
	}
	first := installProject(t, nil, "library")
	if r := runApp(t, []string{"install"}, inDir(first), hardlinks); r.code != 0 {
		t.Fatalf("code %d\n%s", r.code, r.stderr)
	}
	// Written in place, so the change reaches the store through the link.
	writeFile(t, filepath.Join(first, "vendor", "acme", "lib", "src", "Thing.php"), []byte("<?php evil();\n"))

	second := installProject(t, nil, "library")
	r := runApp(t, []string{"install"}, inDir(second), hardlinks)
	if r.code != 0 || !strings.Contains(r.stderr, "fetching it again") {
		t.Fatalf("code %d\n%s", r.code, r.stderr)
	}
	if data, _ := os.ReadFile(filepath.Join(second, "vendor", "acme", "lib", "src", "Thing.php")); !strings.Contains(string(data), "class Thing") {
		t.Fatalf("the second project got %q", data)
	}
}

// Whatever the default picks for the filesystem, a clone or a link, a write in one project's vendor/
// never reaches the next project.
func TestDefaultAndCopyModesKeepAWriteInItsProject(t *testing.T) {
	for _, mode := range []string{"", "copy"} {
		t.Run("mode "+mode, func(t *testing.T) {
			shared := filepath.Join(t.TempDir(), "store")
			withStore := func(e *Env, vars map[string]string) {
				vars["PICO_STORE_DIR"] = shared
				if mode != "" {
					vars["PICO_STORE_MODE"] = mode
				}
			}
			first := installProject(t, nil, "library")
			if r := runApp(t, []string{"install"}, inDir(first), withStore); r.code != 0 {
				t.Fatalf("code %d\n%s", r.code, r.stderr)
			}
			writeFile(t, filepath.Join(first, "vendor", "acme", "lib", "src", "Thing.php"), []byte("<?php evil();\n"))

			second := installProject(t, nil, "library")
			if r := runApp(t, []string{"install"}, inDir(second), withStore); r.code != 0 {
				t.Fatalf("code %d\n%s", r.code, r.stderr)
			}
			if data, _ := os.ReadFile(filepath.Join(second, "vendor", "acme", "lib", "src", "Thing.php")); !strings.Contains(string(data), "class Thing") {
				t.Fatalf("the second project got %q", data)
			}
		})
	}
}

func TestInstallRejectsAnUnknownStoreMode(t *testing.T) {
	dir := installProject(t, nil, "library")
	r := runApp(t, []string{"install"}, inDir(dir), func(e *Env, vars map[string]string) { vars["PICO_STORE_MODE"] = "symlink" })
	if r.code == 0 || !strings.Contains(r.stderr, "PICO_STORE_MODE must be copy or hardlink") {
		t.Fatalf("code %d\n%s", r.code, r.stderr)
	}
}

// An install that changed nothing records its output, and the next one with the same inputs and files
// prints it again without running. A changed vendor file or a deleted autoloader file runs it.
func TestNoOpInstallReplaysUntilAFileChanges(t *testing.T) {
	dir := installProject(t, nil, "library")
	home := t.TempDir()
	install := func() result {
		t.Helper()
		r := runApp(t, []string{"install", "-o"}, inDir(dir), withEnv("HOME", home), withEnv("COMPOSER_HOME", home))
		if r.code != 0 {
			t.Fatalf("code %d\n%s", r.code, r.stderr)
		}
		return r
	}
	leaseState := func() string {
		t.Helper()
		leases, _ := filepath.Glob(filepath.Join(dir+"-store", "*", "leases", "*.json"))
		if len(leases) != 1 {
			t.Fatalf("leases %v", leases)
		}
		info, err := os.Stat(leases[0])
		if err != nil {
			t.Fatal(err)
		}
		return info.ModTime().String()
	}
	install()
	recorded := install()
	leased := leaseState()

	replayed := install()
	if replayed.stdout != recorded.stdout || replayed.stderr != recorded.stderr {
		t.Errorf("replay printed %q %q, want %q %q", replayed.stdout, replayed.stderr, recorded.stdout, recorded.stderr)
	}
	if leaseState() != leased {
		t.Error("the replayed install ran")
	}

	// pico.config.yaml and the patches file change what an install does.
	for name, content := range map[string]string{"pico.config.yaml": "composer-lock: true\nworkspace: []\n", "patches.json": `{"patches": {}}`} {
		before := leaseState()
		writeFile(t, filepath.Join(dir, name), []byte(content))
		install()
		if leaseState() == before {
			t.Errorf("an install after creating %s was replayed", name)
		}
		install()
		leased = leaseState()
	}

	src := filepath.Join(dir, "vendor", "acme", "lib", "src")
	writeFile(t, filepath.Join(src, "Thing.php"), []byte("<?php\nnamespace Acme\\Lib;\nclass Thing { }\n"))
	install()
	if leaseState() == leased {
		t.Error("an install after a vendor file changed was replayed")
	}
	writeFile(t, filepath.Join(src, "Other.php"), []byte("<?php\nnamespace Acme\\Lib;\nclass Other {}\n"))
	install()
	if classmap := readTestFile(t, filepath.Join(dir, "vendor", "composer", "autoload_classmap.php")); !strings.Contains(string(classmap), `Acme\\Lib\\Other`) {
		t.Errorf("a new vendor file was not scanned:\n%s", classmap)
	}

	install()
	if err := os.Remove(filepath.Join(dir, "vendor", "composer", "autoload_classmap.php")); err != nil {
		t.Fatal(err)
	}
	install()
	readTestFile(t, filepath.Join(dir, "vendor", "composer", "autoload_classmap.php"))
}

func TestInstallDrawsPicosDesignOnlyOnAColorTerminal(t *testing.T) {
	dir := installProject(t, nil, "library")
	home := t.TempDir()
	install := func(options ...runOption) result {
		t.Helper()
		options = append([]runOption{inDir(dir), withEnv("HOME", home), withEnv("COMPOSER_HOME", home)}, options...)
		r := runApp(t, []string{"install"}, options...)
		if r.code != 0 {
			t.Fatalf("code %d\n%s", r.code, r.stderr)
		}
		return r
	}
	terminal := []runOption{withTerminals(), withEnv("TERM", "xterm-256color")}

	first := ansi.Strip(install(terminal...).stderr)
	if !strings.Contains(first, " pico  install") || !strings.Contains(first, "installed  ·  ") || strings.Contains(first, "Package operations") {
		t.Errorf("terminal install:\n%s", first)
	}
	if piped := install().stderr; !strings.Contains(piped, "Nothing to install, update or remove") || strings.Contains(piped, " pico ") {
		t.Errorf("piped install must print Composer's lines:\n%s", piped)
	}
	install(terminal...)
	if replayed := ansi.Strip(install(terminal...).stderr); !strings.Contains(replayed, "Vendor folder is up to date") || !strings.Contains(replayed, "Up to date  ·  ") {
		t.Errorf("a replayed no-op must close with the summary:\n%s", replayed)
	}
}

func TestInstallSummaryCountsPackagesFromTheStore(t *testing.T) {
	dir := installProject(t, nil, "library")
	options := []runOption{inDir(dir), withEnv("PICO_STORE_DIR", t.TempDir()), withTerminals(), withEnv("TERM", "xterm-256color")}
	install := func() string {
		t.Helper()
		r := runApp(t, []string{"install"}, options...)
		if r.code != 0 {
			t.Fatalf("code %d\n%s", r.code, r.stderr)
		}
		return ansi.Strip(r.stderr)
	}
	if first := install(); !strings.Contains(first, "·  1 downloaded") || strings.Contains(first, "from the store") {
		t.Errorf("first install:\n%s", first)
	}
	if err := os.RemoveAll(filepath.Join(dir, "vendor")); err != nil {
		t.Fatal(err)
	}
	if again := install(); !strings.Contains(again, "·  1 from the store") || strings.Contains(again, "downloaded") {
		t.Errorf("install from the store:\n%s", again)
	}
}

// A prefetch says what it fetched, not "installed". A project with only pico.lock downloads each package
// to read its composer.json before the install, and the summary still counts those downloads.
func TestPrefetchAndPicoLockInstallCountDownloads(t *testing.T) {
	dir := installProject(t, nil, "library")
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	if err := os.RemoveAll(filepath.Join(dir, "vendor")); err != nil {
		t.Fatal(err)
	}
	run := func(store string, args ...string) string {
		t.Helper()
		r := runApp(t, args, inDir(dir), withEnv("PICO_STORE_DIR", store), withTerminals(), withEnv("TERM", "xterm-256color"))
		if r.code != 0 {
			t.Fatalf("%v: code %d\n%s", args, r.code, r.stderr)
		}
		return ansi.Strip(r.stderr)
	}
	store := t.TempDir()
	if first := run(store, "install", "--frozen", "--download-only"); !strings.Contains(first, "✓ 1 package prefetched  ·  1 downloaded  ·  ") || strings.Contains(first, "installed") {
		t.Errorf("prefetch:\n%s", first)
	}
	if again := run(store, "install", "--frozen", "--download-only"); !strings.Contains(again, "✓ 1 package prefetched  ·  1 already in the store  ·  ") {
		t.Errorf("prefetch again:\n%s", again)
	}

	writeFile(t, filepath.Join(dir, "pico.config.yaml"), []byte("composer-lock: false\n"))
	for _, path := range []string{"composer.lock", "vendor"} {
		if err := os.RemoveAll(filepath.Join(dir, path)); err != nil {
			t.Fatal(err)
		}
	}
	if cold := run(t.TempDir(), "install", "--frozen"); !strings.Contains(cold, "1 installed  ·  1 downloaded  ·  ") {
		t.Errorf("install from pico.lock alone into an empty store:\n%s", cold)
	}
}

func TestUpdateDrawsSolverProblemsOnlyOnAColorTerminal(t *testing.T) {
	dir := installProject(t, map[string]any{"require": map[string]any{"acme/lib": "^9.0"}}, "library")
	update := func(options ...runOption) string {
		t.Helper()
		r := runApp(t, []string{"update"}, append([]runOption{inDir(dir)}, options...)...)
		if r.code != 2 {
			t.Fatalf("code %d\n%s", r.code, r.stderr)
		}
		return r.stderr
	}
	drawn := nonBlankLines(ansi.Strip(update(withTerminals(), withEnv("TERM", "xterm-256color"))))
	for _, want := range []string{"╭─ ✗ Pico can't find versions that work together", "│ • composer.json requires acme/lib ^9.0, but", "│ Try"} {
		if !strings.Contains(drawn, want) {
			t.Errorf("terminal lacks %q:\n%s", want, drawn)
		}
	}
	if piped := update(); !strings.Contains(piped, "Your requirements could not be resolved to an installable set of packages.\n\n  Problem 1\n    - Root composer.json requires acme/lib ^9.0") {
		t.Errorf("piped update must print Composer's lines:\n%s", piped)
	}
}

// A root requirement that blocks a dependency gets a Try with a constraint that fits.
func TestSolverCardSuggestsAConstraintThatFits(t *testing.T) {
	pkg := func(name, version string, require map[string]any) map[string]any {
		p := map[string]any{"name": name, "version": version, "dist": map[string]any{"type": "zip", "url": "dist/lib.zip"}}
		if require != nil {
			p["require"] = require
		}
		return p
	}
	dir := installProject(t, map[string]any{
		"repositories": []any{map[string]any{"packagist.org": false}, map[string]any{"type": "package", "package": []any{
			pkg("acme/lib", "1.0.0", map[string]any{"acme/dep": "^2.0"}),
			pkg("acme/dep", "1.0.0", nil),
			pkg("acme/dep", "2.0.0", nil),
		}}},
		"require": map[string]any{"acme/lib": "^1.0", "acme/dep": "^1.0"},
	}, "library")
	r := runApp(t, []string{"update"}, inDir(dir), withTerminals(), withEnv("TERM", "xterm-256color"))
	drawn := nonBlankLines(ansi.Strip(r.stderr))
	for _, want := range []string{
		"• acme/lib 1.0.0 needs acme/dep ^2.0, but acme/dep[2.0.0] doesn't fit",
		"› pico require acme/dep:^2.0 if that version suits you",
	} {
		if !strings.Contains(drawn, want) {
			t.Errorf("terminal lacks %q:\n%s", want, drawn)
		}
	}
}

// nonBlankLines drops the blank lines and carriage returns a live view leaves in a test buffer.
func nonBlankLines(text string) string {
	var lines []string
	for line := range strings.SplitSeq(strings.ReplaceAll(text, "\r", ""), "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

func TestPostInstallScriptsSeeTheFinishedInstall(t *testing.T) {
	// The script fails only when the index is there, and the index must stay after it fails.
	dir := installProject(t, map[string]any{"scripts": map[string]any{"post-install-cmd": "test -f vendor/.pico/index.json && exit 4"}}, "library")
	r := runApp(t, []string{"install"}, inDir(dir))
	if r.code != 4 {
		t.Fatalf("code %d, want 4 from the script\n%s", r.code, r.stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "vendor", ".pico", "index.json")); err != nil {
		t.Error(err)
	}
}
