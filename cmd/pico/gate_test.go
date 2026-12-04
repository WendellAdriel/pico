package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/WendellAdriel/pico/internal/testvcs"
)

// sandbox returns the command prefix that runs a program with no network at all: a new network namespace
// on Linux, a sandbox profile on macOS. It skips the test when the machine cannot sandbox, or fails it
// when PICO_REQUIRE_SANDBOX=1, as the native checks set.
func sandbox(t *testing.T) []string {
	t.Helper()
	var prefix []string
	switch runtime.GOOS {
	case "linux":
		prefix = []string{"unshare", "-n", "--map-current-user"}
	case "darwin":
		prefix = []string{"sandbox-exec", "-p", "(version 1)(allow default)(deny network*)"}
	}
	probe := exec.CommandContext(t.Context(), prefix[0], append(prefix[1:], "true")...) // #nosec G204 -- fixed sandbox tools.
	if out, err := probe.CombinedOutput(); err != nil {
		if os.Getenv("PICO_REQUIRE_SANDBOX") == "1" {
			t.Fatalf("%s cannot run here, and PICO_REQUIRE_SANDBOX=1 requires it: %v\n%s", prefix[0], err, out)
		}
		t.Skipf("%s cannot run here (%v); set PICO_REQUIRE_SANDBOX=1 to fail instead", prefix[0], err)
	}
	return prefix
}

// gateZip builds a dist archive; files ending in a bin/ path are executable.
func gateZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	for name, body := range files {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(0o644)
		if strings.HasPrefix(name, "bin/") {
			header.SetMode(0o755)
		}
		f, err := w.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write([]byte(body))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}

// gateProject writes a project that needs every kind of CI input: dists behind a URL with a token, a dev
// package, a remote patch and a package installed from git source, all from one server that counts
// requests. Its post-install-cmd loads both libraries through the autoloader. It returns the project,
// the server and its request counter.
func gateProject(t *testing.T, root string) (dir, server string, requests *atomic.Int32) {
	t.Helper()
	requests = &atomic.Int32{}
	files := map[string][]byte{
		"/acme-lib.zip": gateZip(t, map[string]string{
			"composer.json":   `{"name": "acme/lib", "bin": ["bin/tool"], "autoload": {"psr-4": {"Acme\\Lib\\": "src/"}}}`,
			"src/Greeter.php": "<?php\nnamespace Acme\\Lib;\nfinal class Greeter { public function hello(): string { return 'Hello from acme/lib'; } }\n",
			"bin/tool":        "#!/usr/bin/env php\n<?php echo 'tool ok', PHP_EOL;\n",
		}),
		"/acme-tools.zip": gateZip(t, map[string]string{"composer.json": `{"name": "acme/tools"}`}),
		"/fix.patch":      []byte("--- /dev/null\n+++ b/PATCHED\n@@ -0,0 +1 @@\n+patched offline\n"),
	}
	repositories := http.FileServer(http.Dir(root))
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if strings.HasPrefix(r.URL.Path, "/gitlib.git/") {
			// git's dumb HTTP protocol reads the bare repository's files.
			repositories.ServeHTTP(w, r)
			return
		}
		_, _ = w.Write(files[r.URL.Path])
	}))
	t.Cleanup(httpServer.Close)
	server = httpServer.URL

	work := filepath.Join(root, "gitlib")
	writeGateFile(t, filepath.Join(work, "composer.json"), `{"name": "acme/gitlib", "autoload": {"psr-4": {"Acme\\Gitlib\\": "src/"}}}`)
	writeGateFile(t, filepath.Join(work, "src", "Name.php"), "<?php\nnamespace Acme\\Gitlib;\nfinal class Name { public function name(): string { return 'from git'; } }\n")
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"-c", "user.name=Gate", "-c", "user.email=gate@example.com", "commit", "-q", "-m", "init"}} {
		gitIn(t, work, args...)
	}
	commit := strings.TrimSpace(gitIn(t, work, "rev-parse", "HEAD"))
	gitIn(t, root, "clone", "-q", "--bare", work, "gitlib.git")
	gitIn(t, filepath.Join(root, "gitlib.git"), "update-server-info")

	dir = filepath.Join(root, "app")
	manifest := map[string]any{
		"name": "acme/app", "version": "1.0.0",
		"repositories": []any{map[string]any{"packagist.org": false}, map[string]any{"type": "package", "package": []any{
			map[string]any{"name": "acme/lib", "version": "1.0.0", "bin": []any{"bin/tool"}, "autoload": map[string]any{"psr-4": map[string]any{"Acme\\Lib\\": "src/"}},
				"dist": map[string]any{"type": "zip", "url": server + "/acme-lib.zip?access_token=gate-token-123", "reference": "1.0.0"}},
			map[string]any{"name": "acme/tools", "version": "1.0.0", "dist": map[string]any{"type": "zip", "url": server + "/acme-tools.zip", "reference": "1.0.0"}},
			map[string]any{"name": "acme/gitlib", "version": "dev-main", "autoload": map[string]any{"psr-4": map[string]any{"Acme\\Gitlib\\": "src/"}},
				"source": map[string]any{"type": "git", "url": server + "/gitlib.git", "reference": commit}},
		}}},
		"require":     map[string]any{"acme/lib": "^1.0", "acme/gitlib": "dev-main"},
		"require-dev": map[string]any{"acme/tools": "^1.0"},
		"extra":       map[string]any{"patches": map[string]any{"acme/lib": map[string]any{"Add PATCHED": server + "/fix.patch"}}},
		"config":      map[string]any{"secure-http": false},
		"scripts": map[string]any{"post-install-cmd": `@php -r "require 'vendor/autoload.php'; ` +
			`file_put_contents('ran.txt', (new Acme\Lib\Greeter)->hello() . ' and ' . (new Acme\Gitlib\Name)->name());"`},
	}
	data, err := json.MarshalIndent(manifest, "", "    ")
	if err != nil {
		t.Fatal(err)
	}
	writeGateFile(t, filepath.Join(dir, "composer.json"), string(data))
	return dir, server, requests
}

func writeGateFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...) // #nosec G204 -- git on a test repository.
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// machine is a CI machine's home, Composer home, cache and store, which only a restored cache fills.
type machine string

func (m machine) env() []string {
	env := []string{}
	for _, kv := range picoEnv() {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "HOME", "COMPOSER_HOME", "COMPOSER_CACHE_DIR", "PICO_STORE_DIR", "PICO_OFFLINE", "COMPOSER_AUTH", "XDG_DATA_HOME", "XDG_CACHE_HOME":
			continue
		}
		env = append(env, kv)
	}
	return append(env, "HOME="+filepath.Join(string(m), "home"), "COMPOSER_HOME="+filepath.Join(string(m), "home", "composer"),
		"COMPOSER_CACHE_DIR="+filepath.Join(string(m), "cache"), "PICO_STORE_DIR="+filepath.Join(string(m), "store"),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
}

type gateRun struct {
	code           int
	stdout, stderr string
}

// pico runs the binary in dir on this machine, behind prefix when it is set.
func (m machine) pico(t *testing.T, dir string, prefix []string, args ...string) gateRun {
	t.Helper()
	argv := append(append(append([]string{}, prefix...), picoBinary), args...)
	cmd := exec.CommandContext(t.Context(), argv[0], argv[1:]...) // #nosec G204 -- the binary built for this test.
	cmd.Dir, cmd.Env = dir, m.env()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return gateRun{code, stdout.String(), stderr.String()}
}

// cache archives what docs/ci.md says to cache: the store, the patches cache and the git mirrors.
func (m machine) cache(t *testing.T, archive string) {
	t.Helper()
	tar := exec.CommandContext(t.Context(), "tar", "-czf", archive, "-C", string(m), "store", "cache/patches", "cache/vcs") // #nosec G204 -- fixed paths.
	if out, err := tar.CombinedOutput(); err != nil {
		t.Fatalf("tar: %v\n%s", err, out)
	}
}

// restore unpacks a cache onto a new machine, as a CI cache step does.
func restore(t *testing.T, archive, root string) machine {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, "home"), 0o755); err != nil {
		t.Fatal(err)
	}
	tar := exec.CommandContext(t.Context(), "tar", "-xzf", archive, "-C", root) // #nosec G204 -- a test archive.
	if out, err := tar.CombinedOutput(); err != nil {
		t.Fatalf("tar: %v\n%s", err, out)
	}
	return machine(root)
}

// The Phase 13 exit gate: a cache prefetched with the network on, restored on a clean machine, installs
// with the network cut off and runs the project's PHP. A cache that lacks an input fails the same way
// every time and changes nothing.
func TestDisconnectedInstallFromARestoredCache(t *testing.T) {
	testvcs.Require(t, "git", "php", "tar")
	prefix := sandbox(t)
	root := t.TempDir()
	dir, server, requests := gateProject(t, root)

	developer := machine(filepath.Join(root, "developer"))
	// The developer installs once and commits pico.lock and patches.lock.json.
	if r := developer.pico(t, dir, nil, "install", "--no-scripts"); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	if err := os.RemoveAll(filepath.Join(dir, "vendor")); err != nil {
		t.Fatal(err)
	}
	prefetch := func(name string, args ...string) string {
		t.Helper()
		online := machine(filepath.Join(root, name))
		r := online.pico(t, dir, nil, append([]string{"install", "--frozen", "--download-only", "--no-scripts"}, args...)...)
		if r.code != 0 {
			t.Fatalf("prefetch %v: code %d\n%s", args, r.code, r.stderr)
		}
		archive := filepath.Join(root, name+".tgz")
		online.cache(t, archive)
		return archive
	}
	full, production := prefetch("online-dev"), prefetch("online-prod", "--no-dev")
	if _, err := os.Stat(filepath.Join(dir, "vendor")); err == nil {
		t.Fatal("a prefetch created vendor/")
	}
	requests.Store(0)

	reach := exec.CommandContext(t.Context(), prefix[0], append(prefix[1:], "php", "-r", // #nosec G204 -- fixed sandbox tools.
		`exit(@file_get_contents($argv[1]) === false ? 3 : 0);`, server+"/fix.patch")...)
	if err := reach.Run(); err == nil || requests.Load() != 0 {
		t.Fatalf("the sandbox reached the package server (%v, %d requests)", err, requests.Load())
	}

	ci := restore(t, full, filepath.Join(root, "ci"))
	if r := ci.pico(t, dir, prefix, "install", "--frozen", "--offline"); r.code != 0 {
		t.Fatalf("disconnected install: code %d\n%s", r.code, r.stderr)
	}
	if ran, err := os.ReadFile(filepath.Join(dir, "ran.txt")); err != nil || string(ran) != "Hello from acme/lib and from git" {
		t.Errorf("post-install-cmd through the autoloader: %q, %v", ran, err)
	}
	for _, path := range []string{"vendor/acme/lib/PATCHED", "vendor/acme/tools/composer.json", "vendor/acme/gitlib/src/Name.php"} {
		if _, err := os.Stat(filepath.Join(dir, path)); err != nil {
			t.Error(err)
		}
	}
	tool := exec.CommandContext(t.Context(), prefix[0], append(prefix[1:], filepath.Join(dir, "vendor", "bin", "tool"))...) // #nosec G204 -- the installed binary.
	tool.Dir = dir
	if out, err := tool.CombinedOutput(); err != nil || string(out) != "tool ok\n" {
		t.Errorf("vendor/bin/tool: %q, %v", out, err)
	}
	if requests.Load() != 0 {
		t.Errorf("%d requests reached the package server", requests.Load())
	}

	// A production cache for an install with dev packages.
	if err := os.RemoveAll(filepath.Join(dir, "vendor")); err != nil {
		t.Fatal(err)
	}
	picoLock, err := os.ReadFile(filepath.Join(dir, "pico.lock"))
	if err != nil {
		t.Fatal(err)
	}
	var first gateRun
	for i := range 3 {
		r := restore(t, production, filepath.Join(root, "ci-prod", string(rune('a'+i)))).pico(t, dir, prefix, "install", "--frozen", "--offline")
		if r.code != 1 || !strings.Contains(r.stderr, "  - acme/tools 1.0.0 (dev): not in the store\n") {
			t.Fatalf("run %d: code %d\n%s", i+1, r.code, r.stderr)
		}
		if i == 0 {
			first = r
		} else if r != first {
			t.Errorf("run %d differs from the first:\n%s\n---\n%s", i+1, r.stderr, first.stderr)
		}
	}
	// A cache saved without the git mirrors.
	noMirrors := restore(t, full, filepath.Join(root, "ci-no-vcs"))
	if err := os.RemoveAll(filepath.Join(string(noMirrors), "cache", "vcs")); err != nil {
		t.Fatal(err)
	}
	if r := noMirrors.pico(t, dir, prefix, "install", "--frozen", "--offline"); r.code != 1 || !strings.Contains(r.stderr, "  - acme/gitlib dev-main: the git mirror has no ") {
		t.Errorf("an install without the git mirrors: code %d\n%s", r.code, r.stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "vendor")); err == nil {
		t.Error("a failed offline install created vendor/")
	}
	if now, _ := os.ReadFile(filepath.Join(dir, "pico.lock")); !bytes.Equal(now, picoLock) {
		t.Error("a failed offline install changed pico.lock")
	}
	if requests.Load() != 0 {
		t.Errorf("%d requests reached the package server", requests.Load())
	}
}
