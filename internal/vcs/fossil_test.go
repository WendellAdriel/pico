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

func runFossil(t *testing.T, env *Env, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "fossil", args...) // #nosec G204 -- fossil with test arguments.
	cmd.Dir, cmd.Env = dir, env.Environ
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fossil %v: %v\n%s", args, err, out)
	}
}

// fossilUpstream is a repository whose trunk changes a.php in its second check-in, tagged 1.0 before.
func fossilUpstream(t *testing.T, env *Env) string {
	t.Helper()
	testvcs.Require(t, "fossil")
	dir := t.TempDir()
	repo, checkout := filepath.Join(dir, "lib.fossil"), filepath.Join(dir, "checkout")
	if err := os.MkdirAll(checkout, 0o750); err != nil {
		t.Fatal(err)
	}
	runFossil(t, env, dir, "init", repo)
	runFossil(t, env, checkout, "open", repo)
	writeRepoFile(t, filepath.Join(checkout, "a.php"), "one")
	runFossil(t, env, checkout, "add", "a.php")
	runFossil(t, env, checkout, "commit", "-m", "first", "--no-warnings", "--tag", "1.0")
	writeRepoFile(t, filepath.Join(checkout, "a.php"), "second")
	runFossil(t, env, checkout, "commit", "-m", "second", "--no-warnings")
	return repo
}

func TestFossilInstallUpdateAndLocalChanges(t *testing.T) {
	env := svnEnv(t, &scriptedIO{}, "")
	env.Environ = append(env.Environ, "USER=t")
	url := fossilUpstream(t, env)
	d := NewFossilDownloader(env)
	vendor := t.TempDir()
	path, stage := filepath.Join(vendor, "lib"), filepath.Join(vendor, "stage")
	from, to := svnPackage(url, "1.0"), svnPackage(url, "trunk")
	from.Path = path
	if err := d.Install(t.Context(), from, stage); err != nil {
		t.Fatal(err)
	}
	// The clone sits beside the final folder, as in Composer, while the checkout fills the stage.
	if err := os.Rename(stage, path); err != nil {
		t.Fatal(err)
	}
	if content, _ := os.ReadFile(filepath.Join(path, "a.php")); string(content) != "one" || !hasFossilMetadata(path) || !fileExists(path+".fossil") {
		t.Fatalf("installed a.php = %q", content)
	}
	if err := d.Update(t.Context(), from, to, path); err != nil {
		t.Fatal(err)
	}
	if content, _ := os.ReadFile(filepath.Join(path, "a.php")); string(content) != "second" {
		t.Fatalf("updated a.php = %q", content)
	}
	writeRepoFile(t, filepath.Join(path, "a.php"), "edited by hand")
	if changes, err := d.LocalChanges(t.Context(), path); err != nil || !strings.Contains(changes, "a.php") {
		t.Fatalf("edited checkout: %q, %v", changes, err)
	}
	if err := d.Prepare(t.Context(), "uninstall", to, path); err == nil || err.Error() != "Source directory "+path+" has uncommitted changes." {
		t.Errorf("uninstall: %v", err)
	}
	want := "Invalid source reference detected. Reference must not start with a -, given: --force"
	if err := d.Update(t.Context(), to, svnPackage(url, "--force"), path); err == nil || err.Error() != want {
		t.Errorf("dash reference: %v", err)
	}
	env.Environ = []string{"PATH=" + t.TempDir()}
	var missing *MissingToolError
	if err := d.Install(t.Context(), to, filepath.Join(vendor, "other")); !errors.As(err, &missing) || missing.Tool != "fossil" {
		t.Errorf("missing fossil: %v", err)
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
