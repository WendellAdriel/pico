package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// Without composer.lock, validate checks the lock pico.lock holds.
func TestValidateChecksPicoLock(t *testing.T) {
	dir := installProject(t, nil, "library")
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	if err := os.Remove(filepath.Join(dir, "composer.lock")); err != nil {
		t.Fatal(err)
	}
	if r := runApp(t, []string{"validate"}, inDir(dir)); strings.Contains(r.stderr, "Lock file") {
		t.Fatalf("a fresh pico.lock has lock errors:\n%s", r.stderr)
	}

	stale := installProject(t, map[string]any{"require": map[string]any{"acme/lib": "^1.0", "acme/other": "^1.0"}}, "library")
	t.Chdir(dir)
	manifest, err := os.ReadFile(filepath.Join(stale, "composer.json"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "composer.json"), manifest)
	r := runApp(t, []string{"validate"}, inDir(dir))
	if r.code != 2 || !strings.Contains(r.stderr, "The lock file is not up to date") || !strings.Contains(r.stderr, `Required package "acme/other" is not present in the lock file.`) {
		t.Fatalf("code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestValidateDrawsAPanelOnlyOnAColorTerminal(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "composer.json"), []byte(`{"name": "acme/lib", "require": {"php": "*"}}`))
	t.Chdir(dir)
	validate := func(options ...runOption) result {
		t.Helper()
		r := runApp(t, []string{"validate", "--no-check-lock"}, append([]runOption{inDir(dir)}, options...)...)
		if r.code != 2 {
			t.Fatalf("publish errors: code %d\n%s%s", r.code, r.stdout, r.stderr)
		}
		return r
	}

	drawn := ansi.Strip(validate(withTerminals(), withEnv("TERM", "xterm-256color")).stdout)
	for _, want := range []string{"pico  validate  composer.json", "╭─ composer.json", "✗ Cannot be published as a package", "╭─ Warnings", "No license specified",
		"description  The property description is required", "1 error  ·  ", "Next steps"} {
		if !strings.Contains(drawn, want) {
			t.Errorf("panel lacks %q:\n%s", want, drawn)
		}
	}
	if piped := validate().stderr; !strings.Contains(piped, "# General warnings\n- No license specified") || strings.Contains(piped, "╭") {
		t.Errorf("piped validate must print Composer's lines:\n%s", piped)
	}
}
