package vcs

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/testvcs"
)

func hgTestEnv(t *testing.T) *Env {
	t.Helper()
	env := svnEnv(t, &scriptedIO{}, "")
	env.Environ = append(env.Environ, "HGRCPATH=", "HGPLAIN=1", "HGUSER=t <t@example.com>")
	return env
}

func runHg(t *testing.T, env *Env, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "hg", args...) // #nosec G204 -- hg with test arguments.
	cmd.Dir, cmd.Env = dir, env.Environ
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("hg %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// hgUpstream is a repository with two changesets that change a.php.
func hgUpstream(t *testing.T, env *Env) (dir, first, second string) {
	t.Helper()
	testvcs.Require(t, "hg")
	dir = t.TempDir()
	runHg(t, env, dir, "init")
	writeRepoFile(t, filepath.Join(dir, "a.php"), "one")
	runHg(t, env, dir, "commit", "-q", "-A", "-m", "first")
	first = runHg(t, env, dir, "id", "-i", "--debug")
	writeRepoFile(t, filepath.Join(dir, "a.php"), "two")
	runHg(t, env, dir, "commit", "-q", "-m", "second <change>")
	second = runHg(t, env, dir, "id", "-i", "--debug")
	return dir, first, second
}

func TestHgInstallUpdateAndLocalChanges(t *testing.T) {
	env := hgTestEnv(t)
	io := env.IO.(*scriptedIO)
	url, first, second := hgUpstream(t, env)
	d := NewHgDownloader(env)
	path := filepath.Join(t.TempDir(), "lib")
	from, to := svnPackage(url, first), svnPackage(url, second)
	if err := d.Download(t.Context(), from); err != nil {
		t.Fatal(err)
	}
	if err := d.Prepare(t.Context(), "install", from, path); err != nil {
		t.Fatal(err)
	}
	if err := d.Install(t.Context(), from, path); err != nil {
		t.Fatal(err)
	}
	if content, _ := os.ReadFile(filepath.Join(path, "a.php")); string(content) != "one" {
		t.Fatalf("installed a.php = %q", content)
	}
	if err := d.Update(t.Context(), from, to, path); err != nil {
		t.Fatal(err)
	}
	if content, _ := os.ReadFile(filepath.Join(path, "a.php")); string(content) != "two" {
		t.Fatalf("updated a.php = %q", content)
	}
	for _, want := range []string{" Updating to " + second, "    Pulling in changes:", `second \<change>`} {
		if !strings.Contains(io.out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, io.out.String())
		}
	}
	if changes, err := d.LocalChanges(t.Context(), path); err != nil || changes != "" {
		t.Fatalf("clean checkout: %q, %v", changes, err)
	}
	writeRepoFile(t, filepath.Join(path, "a.php"), "edited")
	if changes, err := d.LocalChanges(t.Context(), path); err != nil || changes != "M a.php" {
		t.Fatalf("edited checkout: %q, %v", changes, err)
	}
	// Composer's hg downloader has no prompt: any local change stops an update or uninstall.
	io.interactive = true
	for _, operation := range []string{"update", "uninstall"} {
		if err := d.Prepare(t.Context(), operation, to, path); err == nil || err.Error() != "Source directory "+path+" has uncommitted changes." {
			t.Errorf("%s: %v", operation, err)
		}
	}
}

// A reference starting with a dash never reaches hg (7d519e57e), and a missing hg is named.
func TestHgRejectsDashReferencesAndNamesAMissingTool(t *testing.T) {
	env := hgTestEnv(t)
	url, first, _ := hgUpstream(t, env)
	d := NewHgDownloader(env)
	path := filepath.Join(t.TempDir(), "lib")
	want := "Invalid source reference detected. Reference must not start with a -, given: --config=x"
	if err := d.Install(t.Context(), svnPackage(url, "--config=x"), path); err == nil || err.Error() != want {
		t.Errorf("install: %v", err)
	}
	if err := d.Prepare(t.Context(), "install", svnPackage(url, first), path); err != nil {
		t.Fatal(err)
	}
	if err := d.Install(t.Context(), svnPackage(url, first), path); err != nil {
		t.Fatal(err)
	}
	if err := d.Update(t.Context(), svnPackage(url, first), svnPackage(url, "--config=x"), path); err == nil || err.Error() != want {
		t.Errorf("update: %v", err)
	}
	env.Environ = []string{"PATH=" + t.TempDir()}
	var missing *MissingToolError
	if err := d.Download(t.Context(), svnPackage(url, first)); !errors.As(err, &missing) || missing.Tool != "hg" ||
		err.Error() != "hg was not found in your PATH, skipping source download" {
		t.Errorf("missing hg: %v", err)
	}
}
