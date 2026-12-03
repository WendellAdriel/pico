package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/script"
)

// skeletonRepository writes a path repository holding acme/skeleton 1.0.0 and returns it for --repository.
func skeletonRepository(t *testing.T, manifest string) string {
	t.Helper()
	skeleton := filepath.Join(t.TempDir(), "skeleton")
	writeFile(t, filepath.Join(skeleton, "composer.json"), []byte(manifest))
	writeFile(t, filepath.Join(skeleton, "src", "App.php"), []byte("<?php\n"))
	return `{"type": "path", "url": "` + filepath.ToSlash(skeleton) + `", "options": {"versions": {"acme/skeleton": "1.0.0"}}}`
}

// On a color terminal create-project draws one header and the fetch as one step, installs under it, and
// ends with the Created card. Without a composer.lock in the package, the project gets pico.lock only.
func TestCreateProjectDrawsTheRunUnderOneHeader(t *testing.T) {
	repo := skeletonRepository(t, `{"name": "acme/skeleton", "type": "project", "require": {}, "repositories": [{"packagist.org": false}],
		"scripts": {"post-create-project-cmd": "echo created"}}`)
	dir := t.TempDir()
	r := runApp(t, []string{"create-project", "acme/skeleton", "app", "--repository=" + repo}, startIn(t, dir), withTerminals(), withOneStream(),
		withEnv("TERM", "xterm-256color"), withEnv("COLUMNS", "100"))
	got := ansi.Strip(r.stdout)
	for _, want := range []string{"pico  create-project  acme/skeleton → app", "✓ Copied acme/skeleton 1.0.0",
		"› post-create-project-cmd echo created", "Created app", "acme/skeleton 1.0.0 is ready in", "It uses composer.json;", "› cd app", "› pico init"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
	for _, composer := range []string{"Creating a", "Ignoring the \"home\"", "Installing acme/skeleton", "Created project in"} {
		if strings.Contains(got, composer) {
			t.Errorf("Composer's line %q on a color terminal:\n%s", composer, got)
		}
	}
	if strings.Count(got, "pico  ") != 1 || r.code != 0 {
		t.Errorf("code %d, want one header:\n%s", r.code, got)
	}
	project := filepath.Join(dir, "app")
	if !fsutil.Exists(filepath.Join(project, "pico.lock")) || fsutil.Exists(filepath.Join(project, "composer.lock")) || fsutil.Exists(filepath.Join(project, "pico.yaml")) {
		t.Errorf("want pico.lock only, and composer.json kept: %v", listDir(t, project))
	}
}

// An interrupt while the root package is placed removes the new folder; once it is in place, the folder
// stays, as Composer unregisters its signal handler there.
func TestInterruptedCreateProjectRemovesTheFolderUntilTheRootIsPlaced(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the script uses sleep")
	}
	interrupt := func(t *testing.T, repo string, started func(project string) bool) (string, result) {
		t.Helper()
		dir := t.TempDir()
		project := filepath.Join(dir, "app")
		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(nil)
		go func() {
			for !started(project) && ctx.Err() == nil {
				time.Sleep(20 * time.Millisecond)
			}
			cancel(script.SignalCause{Signal: os.Interrupt})
		}()
		home := t.TempDir()
		writeFile(t, filepath.Join(home, "config.json"), []byte(`{"config":{"secure-http":false}}`))
		r := runAppContext(t, ctx, []string{"create-project", "acme/skeleton", "app", "--repository=" + repo}, startIn(t, dir), withEnv("COMPOSER_HOME", home))
		return project, r
	}

	t.Run("while downloading the root", func(t *testing.T) {
		var downloading atomic.Bool
		server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			downloading.Store(true)
			<-r.Context().Done()
		}))
		defer server.Close()
		repo := `{"type": "package", "package": {"name": "acme/skeleton", "version": "1.0.0", "type": "project",
			"dist": {"type": "zip", "url": "` + server.URL + `/skeleton.zip"}}}`
		project, r := interrupt(t, repo, func(string) bool { return downloading.Load() })
		if fsutil.Exists(project) {
			t.Errorf("code %d, %s is still there: %v\n%s", r.code, project, listDir(t, project), r.stderr)
		}
	})

	t.Run("in post-create-project-cmd", func(t *testing.T) {
		repo := skeletonRepository(t, `{"name": "acme/skeleton", "type": "project", "require": {}, "repositories": [{"packagist.org": false}],
			"scripts": {"post-create-project-cmd": "touch started && sleep 1"}}`)
		project, r := interrupt(t, repo, func(project string) bool { return fsutil.Exists(filepath.Join(project, "started")) })
		if !fsutil.Exists(filepath.Join(project, "composer.json")) {
			t.Errorf("code %d, the project was removed after its root package was placed\n%s", r.code, r.stderr)
		}
	})
}

// After --no-install the card says the dependencies still need installing, and no summary line prints.
func TestCreateProjectNoInstallSuggestsInstall(t *testing.T) {
	repo := skeletonRepository(t, `{"name": "acme/skeleton", "type": "project", "require": {"acme/lib": "^1.0"}}`)
	dir := t.TempDir()
	r := runApp(t, []string{"create-project", "acme/skeleton", "app", "--no-install", "--prefer-install=dist", "--repository=" + repo}, startIn(t, dir), withTerminals(), withOneStream(),
		withEnv("TERM", "xterm-256color"), withEnv("COLUMNS", "100"))
	got := ansi.Strip(r.stdout)
	if r.code != 0 || !strings.Contains(got, "Dependencies are not installed yet (--no-install).") || !strings.Contains(got, "› pico install") ||
		strings.Contains(got, "pico init") || strings.Contains(got, " ms\n") {
		t.Errorf("code %d, output:\n%s", r.code, got)
	}
}

// A folder that is not empty fails before anything is fetched, and its card names the folder.
func TestCreateProjectRefusesAFolderThatIsNotEmpty(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "app", "keep.txt"), []byte("mine\n"))
	r := runApp(t, []string{"create-project", "acme/skeleton", "app", "--repository={\"packagist.org\": false}"}, startIn(t, dir), withTerminals(), withOneStream(),
		withEnv("TERM", "xterm-256color"), withEnv("COLUMNS", "100"))
	got := ansi.Strip(r.stdout)
	if r.code != 1 || !strings.Contains(got, "app is not empty") || !strings.Contains(got, "pico create-project acme/skeleton <another-folder>") {
		t.Errorf("code %d, output:\n%s", r.code, got)
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "app")); len(entries) != 1 {
		t.Errorf("the folder changed: %v", entries)
	}
}

// startIn runs Pico from dir, changing the process's directory too as create-project does, so relative
// paths resolve in the new project. t.Chdir restores it.
func startIn(t *testing.T, dir string) runOption {
	t.Helper()
	t.Chdir(dir)
	cwd := dir
	return func(e *Env, vars map[string]string) {
		vars["PICO_STORE_DIR"] = filepath.Join(dir, "..", filepath.Base(dir)+"-store")
		e.Getwd = func() (string, error) { return cwd, nil }
		e.Chdir = func(to string) error {
			cwd = to
			return os.Chdir(to)
		}
	}
}

func listDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name()
	}
	return names
}

// A project installed from git loses its .git without interaction, as Composer removes it then, and keeps
// it with --keep-vcs. Once the history is gone, self.version constraints become the package's version.
func TestCreateProjectFromSourceRemovesTheVCSHistory(t *testing.T) {
	source := filepath.Join(t.TempDir(), "skeleton")
	writeFile(t, filepath.Join(source, "composer.json"), []byte(`{"name": "acme/skeleton", "type": "project", "replace": {"acme/core": "self.version"}}`))
	git := func(args ...string) string {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", source, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...) // #nosec G204 -- git with the test's own arguments.
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("add", ".")
	git("commit", "-qm", "init")
	repo := `{"type": "package", "package": {"name": "acme/skeleton", "version": "1.0.0", "type": "project", "source": {"type": "git", "url": "` +
		filepath.ToSlash(source) + `", "reference": "` + git("rev-parse", "HEAD") + `"}}}`
	for _, tc := range []struct {
		flag    string
		keepGit bool
	}{{"--no-scripts", false}, {"--remove-vcs", false}, {"--keep-vcs", true}} {
		dir := t.TempDir()
		r := runApp(t, []string{"create-project", "acme/skeleton", "app", tc.flag, "--no-install", "--repository=" + repo}, startIn(t, dir))
		project := filepath.Join(dir, "app")
		if r.code != 0 || fsutil.Exists(filepath.Join(project, ".git")) != tc.keepGit {
			t.Fatalf("%s: code %d, files %v:\n%s", tc.flag, r.code, listDir(t, project), r.stderr)
		}
		pinned := strings.Contains(string(readTestFile(t, filepath.Join(project, "composer.json"))), `"acme/core": "1.0.0"`)
		if pinned == tc.keepGit {
			t.Errorf("%s: self.version pinned %v:\n%s", tc.flag, pinned, readTestFile(t, filepath.Join(project, "composer.json")))
		}
	}
}
