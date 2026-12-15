package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/lock"
)

// bumpProject changes into a project requiring acme/lib ^1.0 and, for dev, acme/tool ^2.0, locked at
// 1.2.1 and 2.4.0. extra adds keys to composer.json, such as its type.
func bumpProject(t *testing.T, extra map[string]any) string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	manifest := map[string]any{"name": "acme/app", "require": map[string]any{"acme/lib": "^1.0"}, "require-dev": map[string]any{"acme/tool": "^2.0"}}
	for key, value := range extra {
		manifest[key] = value
	}
	composerJSON, err := json.MarshalIndent(manifest, "", "    ")
	if err != nil {
		t.Fatal(err)
	}
	composerJSON = append(composerJSON, '\n')
	writeFile(t, filepath.Join(dir, "composer.json"), composerJSON)
	hash, err := lock.ContentHash(composerJSON)
	if err != nil {
		t.Fatal(err)
	}
	composerLock, err := json.MarshalIndent(map[string]any{
		"content-hash": hash,
		"packages":     []any{map[string]any{"name": "acme/lib", "version": "1.2.1", "type": "library"}},
		"packages-dev": []any{map[string]any{"name": "acme/tool", "version": "2.4.0", "type": "library"}},
		"aliases":      []any{}, "minimum-stability": "stable", "stability-flags": map[string]any{}, "prefer-stable": false,
		"prefer-lowest": false, "platform": map[string]any{}, "platform-dev": map[string]any{}, "plugin-api-version": "2.6.0",
	}, "", "    ")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "composer.lock"), composerLock)
	return dir
}

// Piped, bump raises each lower bound to the locked version, prints Composer's line and refreshes the
// lock's content hash.
func TestBumpMatchesComposer(t *testing.T) {
	dir := bumpProject(t, map[string]any{"type": "project"})
	r := runApp(t, []string{"bump"}, inDir(dir))
	if r.code != 0 || r.stdout != "./composer.json has been updated (2 changes).\n" {
		t.Fatalf("code %d, stdout %q, stderr %s", r.code, r.stdout, r.stderr)
	}
	composerJSON := mustRead(t, filepath.Join(dir, "composer.json"))
	for _, want := range []string{`"acme/lib": "^1.2.1"`, `"acme/tool": "^2.4"`} {
		if !strings.Contains(string(composerJSON), want) {
			t.Errorf("composer.json lacks %s:\n%s", want, composerJSON)
		}
	}
	hash, _ := lock.ContentHash(composerJSON)
	if picoLock := string(mustRead(t, filepath.Join(dir, "pico.lock"))); !strings.Contains(picoLock, hash) {
		t.Errorf("pico.lock lacks the new content hash %s", hash)
	}
	if r = runApp(t, []string{"bump"}, inDir(dir)); r.code != 0 || r.stdout != "No requirements to update in ./composer.json.\n" {
		t.Errorf("second bump: code %d, stdout %q, stderr %s", r.code, r.stdout, r.stderr)
	}
}

// --dry-run lists the changes, writes nothing and exits 1; -D keeps to require-dev.
func TestBumpDryRun(t *testing.T) {
	dir := bumpProject(t, map[string]any{"type": "project"})
	before := mustRead(t, filepath.Join(dir, "composer.json"))
	r := runApp(t, []string{"bump", "--dry-run", "-D"}, inDir(dir))
	want := "./composer.json would be updated with:\n - require-dev.acme/tool: ^2.4\n"
	if r.code != 1 || r.stdout != want {
		t.Fatalf("code %d, stdout %q, want %q", r.code, r.stdout, want)
	}
	if after := mustRead(t, filepath.Join(dir, "composer.json")); string(after) != string(before) {
		t.Errorf("composer.json changed:\n%s", after)
	}
}

// A library gets Composer's three warning lines, and a stale lock stops bump with exit code 2.
func TestBumpWarnsLibrariesAndRefusesAStaleLock(t *testing.T) {
	dir := bumpProject(t, nil)
	r := runApp(t, []string{"bump", "--dry-run"}, inDir(dir))
	for _, want := range []string{"Warning: Bumping dependency constraints is not recommended for libraries", `pico config type project`, "Alternatively you can use --dev-only"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, r.stderr)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "composer.json"), []byte(`{"name": "acme/app", "type": "project", "require": {"acme/lib": "^1.1"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r = runApp(t, []string{"bump"}, inDir(dir))
	if r.code != 2 || !strings.Contains(r.stderr, "The lock file is not up to date with the latest changes in composer.json.") {
		t.Errorf("code %d, stderr %s", r.code, r.stderr)
	}
}

// On a color terminal bump draws the changed constraints and what it wrote.
func TestBumpDrawsTheConstraints(t *testing.T) {
	dir := bumpProject(t, map[string]any{"type": "project"})
	r := runApp(t, []string{"bump"}, inDir(dir), withTerminals(), withOneStream(), withEnv("TERM", "xterm-256color"))
	got := ansi.Strip(r.stdout)
	for _, want := range []string{"pico  bump  composer.json", "Constraints", "require      acme/lib   ^1.0  →  ^1.2.1",
		"require-dev  acme/tool  ^2.0  →  ^2.4", "✓ 2 constraints bumped  ·  composer.json updated  ·  pico.lock hash refreshed"} {
		if r.code != 0 || !strings.Contains(got, want) {
			t.Errorf("code %d, want %q in:\n%s", r.code, want, got)
		}
	}
}

// On a color terminal a library's warning is a card that suggests --dev-only.
func TestBumpDrawsTheLibraryWarning(t *testing.T) {
	dir := bumpProject(t, nil)
	r := runApp(t, []string{"bump", "--dry-run"}, inDir(dir), withTerminals(), withOneStream(), withEnv("TERM", "xterm-256color"))
	got := ansi.Strip(r.stdout)
	for _, want := range []string{"pico  bump  composer.json · dry run", "acme/app is a library", "pico bump --dev-only", "pico config type project",
		"2 constraints would change  ·  nothing written  ·  exit 1"} {
		if r.code != 1 || !strings.Contains(got, want) {
			t.Errorf("code %d, want %q in:\n%s", r.code, want, got)
		}
	}
}

// Without a lock, bump reads the installed packages.
func TestBumpReadsInstalledPackagesWithoutALock(t *testing.T) {
	dir := bumpProject(t, map[string]any{"type": "project"})
	if err := os.Remove(filepath.Join(dir, "composer.lock")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "vendor", "composer", "installed.json"), []byte(`{"packages": [
    {"name": "acme/lib", "version": "1.3.0", "version_normalized": "1.3.0.0", "type": "library"}
], "dev": true, "dev-package-names": []}
`))
	// A package without its folder doesn't count as installed.
	if err := os.MkdirAll(filepath.Join(dir, "vendor", "acme", "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := runApp(t, []string{"bump", "--dry-run"}, inDir(dir))
	want := "./composer.json would be updated with:\n - require.acme/lib: ^1.3\n"
	if r.code != 1 || r.stdout != want {
		t.Fatalf("code %d, stdout %q, want %q, stderr %s", r.code, r.stdout, want, r.stderr)
	}
}
