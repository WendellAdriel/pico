package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestDependsDrawsDependentsOnAColorTerminal(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	manifest, err := json.Marshal(map[string]any{
		"name": "acme/app", "version": "1.0.0",
		"repositories": []any{map[string]any{"packagist.org": false}, map[string]any{"type": "package", "package": []any{
			map[string]any{"name": "acme/log", "version": "1.0.0", "type": "metapackage"},
			map[string]any{"name": "acme/log", "version": "2.0.0", "type": "metapackage"},
			map[string]any{"name": "acme/web", "version": "1.0.0", "type": "metapackage", "require": map[string]any{"acme/log": "^1.0"}},
		}}},
		"require": map[string]any{"acme/web": "^1.0", "acme/log": "^1.0"},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "composer.json"), manifest)
	if r := runApp(t, []string{"update"}, inDir(dir)); r.code != 0 {
		t.Fatalf("update: code %d\n%s", r.code, r.stderr)
	}

	r := runApp(t, []string{"depends", "acme/log"}, inDir(dir), withTerminals(), withEnv("TERM", "xterm-256color"))
	got := ansi.Strip(r.stdout)
	for _, want := range []string{"Why acme/log is installed", "composer.json         requires acme/log ^1.0", "acme/web       1.0.0  requires acme/log ^1.0"} {
		if !strings.Contains(got, want) {
			t.Errorf("depends lacks %q:\n%s", want, got)
		}
	}
	r = runApp(t, []string{"why-not", "acme/log", "2.0"}, inDir(dir), withTerminals(), withEnv("TERM", "xterm-256color"))
	if got := ansi.Strip(r.stdout + r.stderr); !strings.Contains(got, "What prevents acme/log 2.0") || !strings.Contains(got, `pico require "acme/log:2.0" --dry-run`) {
		t.Errorf("why-not must name what blocks the version and suggest a dry run:\n%s", got)
	}
	if piped := runApp(t, []string{"depends", "acme/log"}, inDir(dir)); !strings.Contains(piped.stdout, "acme/web 1.0.0 requires acme/log (^1.0)") {
		t.Errorf("piped depends must print Composer's table:\n%s", piped.stdout)
	}
}
