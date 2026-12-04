package cli

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/lock"
)

// offlinePatch adds a file to acme/lib, served as /fix.patch.
const offlinePatch = "--- /dev/null\n+++ b/PATCHED\n@@ -0,0 +1 @@\n+yes\n"

// offlineProject locks acme/lib and the dev package acme/tools from a server that counts every request,
// notifications included; its post-install script records COMPOSER_DISABLE_NETWORK in network.txt.
func offlineProject(t *testing.T, more ...func(manifest map[string]any, locked *[]any, server string)) (string, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	zips := map[string][]byte{"/fix.patch": []byte(offlinePatch)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = w.Write(zips[r.URL.Path])
	}))
	t.Cleanup(server.Close)

	dir := t.TempDir()
	t.Chdir(dir)
	pkg := func(name string) map[string]any {
		var archive bytes.Buffer
		w := zip.NewWriter(&archive)
		f, err := w.Create("composer.json")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write([]byte(`{"name": "` + name + `"}`))
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		path := "/" + strings.ReplaceAll(name, "/", "-") + ".zip"
		zips[path] = archive.Bytes()
		return map[string]any{"name": name, "version": "1.0.0", "type": "library", "notification-url": server.URL + "/notify",
			"dist": map[string]any{"type": "zip", "url": server.URL + path, "reference": "1.0.0"}}
	}
	lib, tools := pkg("acme/lib"), pkg("acme/tools")
	locked := []any{lib}
	manifest := map[string]any{
		"name": "acme/app", "version": "1.0.0",
		"require": map[string]any{"acme/lib": "^1.0"}, "require-dev": map[string]any{"acme/tools": "^1.0"},
		"config":  map[string]any{"secure-http": false, "notify-on-install": true},
		"scripts": map[string]any{"post-install-cmd": `@php -r "file_put_contents('network.txt', getenv('COMPOSER_DISABLE_NETWORK'));"`},
	}
	for _, add := range more {
		add(manifest, &locked, server.URL)
	}
	manifest["repositories"] = []any{map[string]any{"packagist.org": false}, map[string]any{"type": "package", "package": append(slices.Clone(locked), tools)}}
	composerJSON, err := json.MarshalIndent(manifest, "", "    ")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "composer.json"), composerJSON)
	hash, err := lock.ContentHash(composerJSON)
	if err != nil {
		t.Fatal(err)
	}
	stability, ok := manifest["minimum-stability"]
	if !ok {
		stability = "stable"
	}
	composerLock, err := json.MarshalIndent(map[string]any{
		"content-hash": hash, "packages": locked, "packages-dev": []any{tools}, "aliases": []any{},
		"minimum-stability": stability, "stability-flags": map[string]any{}, "prefer-stable": false, "prefer-lowest": false,
		"platform": map[string]any{}, "platform-dev": map[string]any{}, "plugin-api-version": "2.6.0",
	}, "", "    ")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "composer.lock"), append(composerLock, '\n'))
	return dir, &requests
}

// An offline install with an empty store contacts nothing, lists every missing package, and changes
// nothing, where the default install fetches what the store lacks.
func TestOfflineInstallFailsBeforeChangingAnything(t *testing.T) {
	for _, c := range []struct {
		name    string
		args    []string
		options []runOption
	}{
		{"flag", []string{"install", "--offline"}, nil},
		{"PICO_OFFLINE", []string{"install"}, []runOption{withEnv("PICO_OFFLINE", "1")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, requests := offlineProject(t)
			composerLock := readTestFile(t, filepath.Join(dir, "composer.lock"))
			r := runApp(t, c.args, append([]runOption{inDir(dir)}, c.options...)...)
			if r.code != 1 || requests.Load() != 0 {
				t.Fatalf("code %d, %d requests\n%s", r.code, requests.Load(), r.stderr)
			}
			for _, want := range []string{
				"Offline install is missing 2 inputs, nothing was changed:\n  - acme/lib 1.0.0: not in the store\n  - acme/tools 1.0.0 (dev): not in the store\n",
				"Fetch them while online: pico install --frozen --download-only",
			} {
				if !strings.Contains(r.stderr, want) {
					t.Errorf("output lacks %q:\n%s", want, r.stderr)
				}
			}
			for _, path := range []string{"vendor", "pico.lock", "network.txt"} {
				if _, err := os.Stat(filepath.Join(dir, path)); err == nil {
					t.Errorf("a failed offline install wrote %s", path)
				}
			}
			if !bytes.Equal(readTestFile(t, filepath.Join(dir, "composer.lock")), composerLock) {
				t.Error("a failed offline install changed composer.lock")
			}
		})
	}

	dir, requests := offlineProject(t)
	r := runApp(t, []string{"install", "--offline"}, inDir(dir), withTerminals(), withEnv("TERM", "xterm-256color"))
	drawn := nonBlankLines(ansi.Strip(r.stderr))
	for _, want := range []string{"pico  install  composer.lock  offline", "╭─ ✗ Offline install is missing 2 inputs", "│ acme/tools  1.0.0  not in the store · dev", "› pico install --frozen --download-only while online"} {
		if !strings.Contains(drawn, want) {
			t.Errorf("terminal lacks %q:\n%s", want, drawn)
		}
	}
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 || requests.Load() == 0 {
		t.Fatalf("the default install fetches what the store lacks: code %d, %d requests\n%s", r.code, requests.Load(), r.stderr)
	}
}

// A frozen prefetch fills the store, then a frozen offline install of the same packages contacts nothing,
// runs its scripts with the network off, and sends no install notification.
func TestPrefetchThenOfflineInstall(t *testing.T) {
	dir, requests := offlineProject(t)
	if r := runApp(t, []string{"install", "--no-scripts"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install to write pico.lock: code %d\n%s", r.code, r.stderr)
	}
	// A new store and cache and no vendor/: this machine has only the project's files.
	machine := t.TempDir()
	run := func(args ...string) result {
		t.Helper()
		requests.Store(0)
		return runApp(t, args, inDir(dir), withEnv("PICO_STORE_DIR", filepath.Join(machine, "store")),
			withEnv("COMPOSER_CACHE_DIR", filepath.Join(machine, "cache")))
	}
	if err := os.RemoveAll(filepath.Join(dir, "vendor")); err != nil {
		t.Fatal(err)
	}

	if r := run("install", "--frozen", "--download-only", "--no-dev"); r.code != 0 || requests.Load() != 1 {
		t.Fatalf("production prefetch: code %d, %d requests\n%s", r.code, requests.Load(), r.stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "vendor", "acme")); err == nil {
		t.Fatal("a prefetch installed packages")
	}
	if r := run("install", "--frozen", "--offline"); r.code != 1 || requests.Load() != 0 ||
		!strings.Contains(r.stderr, "missing 1 input,") || !strings.Contains(r.stderr, "acme/tools 1.0.0 (dev)") {
		t.Fatalf("offline install with dev after a production prefetch: code %d, %d requests\n%s", r.code, requests.Load(), r.stderr)
	}
	r := run("install", "--frozen", "--offline", "--no-dev", "-v")
	if r.code != 0 || requests.Load() != 0 || !strings.Contains(r.stderr, "Skipping notify-on-install: the install is offline") {
		t.Fatalf("offline production install: code %d, %d requests\n%s", r.code, requests.Load(), r.stderr)
	}
	if network := string(readTestFile(t, filepath.Join(dir, "network.txt"))); network != "1" {
		t.Errorf("scripts saw COMPOSER_DISABLE_NETWORK=%q", network)
	}
	for _, path := range []string{"vendor/acme/lib/composer.json", "vendor/autoload.php"} {
		if _, err := os.Stat(filepath.Join(dir, path)); err != nil {
			t.Error(err)
		}
	}

	if r := run("install", "--frozen", "--download-only"); r.code != 0 || requests.Load() != 1 {
		t.Fatalf("full prefetch: code %d, %d requests\n%s", r.code, requests.Load(), r.stderr)
	}
	if err := os.RemoveAll(filepath.Join(dir, "vendor")); err != nil {
		t.Fatal(err)
	}
	if r := run("install", "--frozen", "--offline"); r.code != 0 || requests.Load() != 0 {
		t.Fatalf("offline install after a full prefetch: code %d, %d requests\n%s", r.code, requests.Load(), r.stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "vendor", "acme", "tools")); err != nil {
		t.Error(err)
	}
}

func TestOfflineInstallRefusesAnAudit(t *testing.T) {
	dir, requests := offlineProject(t)
	r := runApp(t, []string{"install", "--offline", "--audit"}, inDir(dir))
	if r.code != 1 || requests.Load() != 0 || !strings.Contains(r.stderr, "--audit needs the network, and --offline turns it off. Nothing was changed.") {
		t.Fatalf("code %d, %d requests\n%s", r.code, requests.Load(), r.stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "vendor")); err == nil {
		t.Error("a refused offline audit created vendor/")
	}
	drawn := nonBlankLines(ansi.Strip(runApp(t, []string{"install", "--offline", "--audit"}, inDir(dir), withTerminals(), withEnv("TERM", "xterm-256color")).stderr))
	for _, want := range []string{"╭─ ✗ --audit needs the network", "› pico install --frozen --offline without --audit", "› pico audit later, with the network on"} {
		if !strings.Contains(drawn, want) {
			t.Errorf("terminal lacks %q:\n%s", want, drawn)
		}
	}
}

// A project that keeps only pico.lock rebuilds its lock data from the store, so offline it must list the
// packages the store lacks instead of failing on the first one it cannot read.
func TestOfflineInstallFromPicoLockAlone(t *testing.T) {
	dir, requests := offlineProject(t)
	writeFile(t, filepath.Join(dir, "pico.config.yaml"), []byte("composer-lock: false\n"))
	if r := runApp(t, []string{"install", "--no-scripts"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install to write pico.lock: code %d\n%s", r.code, r.stderr)
	}
	for _, path := range []string{"composer.lock", "vendor"} {
		if err := os.RemoveAll(filepath.Join(dir, path)); err != nil {
			t.Fatal(err)
		}
	}
	machine := t.TempDir()
	run := func(args ...string) result {
		t.Helper()
		requests.Store(0)
		return runApp(t, args, inDir(dir), withEnv("PICO_STORE_DIR", filepath.Join(machine, "store")),
			withEnv("COMPOSER_CACHE_DIR", filepath.Join(machine, "cache")))
	}
	if r := run("install", "--frozen", "--offline"); r.code != 1 || requests.Load() != 0 || !strings.Contains(r.stderr, "missing 2 inputs") {
		t.Fatalf("offline install with an empty store: code %d, %d requests\n%s", r.code, requests.Load(), r.stderr)
	}
	if r := run("install", "--frozen", "--download-only"); r.code != 0 {
		t.Fatalf("prefetch: code %d\n%s", r.code, r.stderr)
	}
	if r := run("install", "--frozen", "--offline"); r.code != 0 || requests.Load() != 0 {
		t.Fatalf("offline install after the prefetch: code %d, %d requests\n%s", r.code, requests.Load(), r.stderr)
	}
}

// withRemotePatch patches acme/lib with /fix.patch from the server.
func withRemotePatch(manifest map[string]any, _ *[]any, server string) {
	manifest["extra"] = map[string]any{"patches": map[string]any{"acme/lib": map[string]any{"Add PATCHED": server + "/fix.patch"}}}
}

// withGitSource adds acme/private, which installs from a git repository on the server.
func withGitSource(manifest map[string]any, locked *[]any, server string) {
	gitSourceAt(server+"/private.git")(manifest, locked, server)
}

// gitSourceAt adds acme/private, which installs from the git repository at url.
func gitSourceAt(url string) func(map[string]any, *[]any, string) {
	return func(manifest map[string]any, locked *[]any, _ string) {
		manifest["require"].(map[string]any)["acme/private"] = "dev-main"
		manifest["minimum-stability"] = "dev"
		*locked = append(*locked, map[string]any{"name": "acme/private", "version": "dev-main", "type": "library",
			"source": map[string]any{"type": "git", "url": url, "reference": "4f2a9c1e0123456789abcdef0123456789abcdef"}})
	}
}

// The offline check lists every kind of missing input at once: dists, a git source and a remote patch.
func TestOfflineInstallListsEveryMissingInput(t *testing.T) {
	dir, requests := offlineProject(t, withRemotePatch, withGitSource)
	r := runApp(t, []string{"install", "--offline"}, inDir(dir))
	want := "  - acme/lib 1.0.0: not in the store\n  - acme/private dev-main: the git mirror has no 4f2a9c1\n" +
		"  - acme/tools 1.0.0 (dev): not in the store\n  - acme/lib patch: fix.patch not cached\n"
	if r.code != 1 || requests.Load() != 0 || !strings.Contains(r.stderr, "missing 4 inputs") || !strings.Contains(r.stderr, want) {
		t.Fatalf("code %d, %d requests\n%s", r.code, requests.Load(), r.stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "patches.lock.json")); err == nil {
		t.Error("a failed offline install wrote patches.lock.json")
	}
}

// A frozen prefetch also caches the remote patches, so the offline install applies them.
func TestPrefetchCachesRemotePatches(t *testing.T) {
	dir, requests := offlineProject(t, withRemotePatch)
	if r := runApp(t, []string{"install", "--no-scripts"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install to write the lock files: code %d\n%s", r.code, r.stderr)
	}
	if err := os.RemoveAll(filepath.Join(dir, "vendor")); err != nil {
		t.Fatal(err)
	}
	machine := t.TempDir()
	run := func(args ...string) result {
		t.Helper()
		requests.Store(0)
		return runApp(t, args, inDir(dir), withEnv("PICO_STORE_DIR", filepath.Join(machine, "store")),
			withEnv("COMPOSER_CACHE_DIR", filepath.Join(machine, "cache")))
	}
	if r := run("install", "--frozen", "--download-only", "--no-dev"); r.code != 0 || requests.Load() != 2 {
		t.Fatalf("prefetch: code %d, %d requests\n%s", r.code, requests.Load(), r.stderr)
	}
	if r := run("install", "--frozen", "--offline", "--no-dev"); r.code != 0 || requests.Load() != 0 {
		t.Fatalf("offline install: code %d, %d requests\n%s", r.code, requests.Load(), r.stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "vendor", "acme", "lib", "PATCHED")); err != nil {
		t.Error(err)
	}
}

// withLocalPatch patches acme/lib with a patch file in the project.
func withLocalPatch(manifest map[string]any, _ *[]any, _ string) {
	manifest["extra"] = map[string]any{"patches": map[string]any{"acme/lib": map[string]any{"Add PATCHED": "fix.patch"}}}
}

// Each case could write a file before the check failed: the resolved lock without one, patches.lock.json
// from local patches, or vendor/ from a git source the check took for available.
func TestOfflineInstallWritesNothingWhenItFails(t *testing.T) {
	for _, c := range []struct {
		name  string
		more  []func(map[string]any, *[]any, string)
		setup func(t *testing.T, dir string)
		want  string
	}{
		{"no lock file", nil, func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "composer.lock")); err != nil {
				t.Fatal(err)
			}
		}, "--offline needs a lock file, and there is none. Nothing was changed."},
		{"local patch", []func(map[string]any, *[]any, string){withLocalPatch}, func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, "fix.patch"), []byte(offlinePatch))
		}, "missing 2 inputs"},
		{"git source on a local path", []func(map[string]any, *[]any, string){gitSourceAt("/srv/private.git")}, func(*testing.T, string) {},
			"acme/private dev-main: the git mirror has no 4f2a9c1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, requests := offlineProject(t, c.more...)
			c.setup(t, dir)
			r := runApp(t, []string{"install", "--offline"}, inDir(dir))
			if r.code != 1 || requests.Load() != 0 || !strings.Contains(r.stderr, c.want) {
				t.Fatalf("code %d, %d requests\n%s", r.code, requests.Load(), r.stderr)
			}
			for _, path := range []string{"vendor", "pico.lock", "patches.lock.json"} {
				if _, err := os.Stat(filepath.Join(dir, path)); err == nil {
					t.Errorf("a failed offline install wrote %s", path)
				}
			}
		})
	}
}
