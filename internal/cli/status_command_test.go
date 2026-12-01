package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// A git checkout reports its edited files, the commits no remote has and a commit other than the locked
// one. A feature branch guesses as the branch it came from, as Composer guesses it.
func TestStatusReportsAGitCheckout(t *testing.T) {
	const thing = "<?php\nnamespace Acme\\Lib;\nclass Thing {}\n"
	lib, commit := gitLib(t, thing)
	dir := t.TempDir()
	t.Chdir(dir)
	manifest, err := json.Marshal(map[string]any{
		"repositories": []any{map[string]any{"packagist.org": false}, map[string]any{"type": "package", "package": map[string]any{
			"name": "acme/lib", "version": "dev-main", "source": map[string]any{"type": "git", "url": lib, "reference": commit}}}},
		"require":           map[string]any{"acme/lib": "dev-main"},
		"minimum-stability": "dev",
	})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "composer.json"), manifest)
	if r := runApp(t, []string{"update"}, inDir(dir)); r.code != 0 {
		t.Fatalf("update: code %d\n%s", r.code, r.stderr)
	}
	if r := runApp(t, []string{"status"}, inDir(dir)); r.code != 0 || r.stderr != "No local changes\n" {
		t.Fatalf("a clean checkout: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}

	checkout := filepath.Join(dir, "vendor", "acme", "lib")
	writeFile(t, filepath.Join(checkout, "src", "Thing.php"), []byte(thing+"// edited\n"))
	r := runApp(t, []string{"status", "-v"}, inDir(dir))
	if r.code != 1 || !strings.Contains(r.stdout, checkout+":\n    M src/Thing.php") {
		t.Fatalf("an edited checkout: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}

	runGit(t, checkout, "checkout", "-q", "-b", "local")
	newCommit := gitCommit(t, checkout)
	r = runApp(t, []string{"status", "-v"}, inDir(dir))
	for _, want := range []string{"Branch local could not be found on any remote and appears to be unpushed", "From dev-main to dev-main"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("a new commit on a local branch lacks %q:\n%s%s", want, r.stdout, r.stderr)
		}
	}
	if r.code != 2+4 {
		t.Errorf("exit code %d, want unpushed (2) plus a version change (4)", r.code)
	}
	if r := runApp(t, []string{"status", "-vv"}, inDir(dir)); !strings.Contains(r.stdout, "("+commit+") to dev-main ("+newCommit+")") {
		t.Errorf("-vv must add the refs:\n%s", r.stdout)
	}
}
