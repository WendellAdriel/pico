package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// Decision 0016: on a color terminal every command prints its header first, and a warning from loading the
// project prints under it, once.
func TestCommandsPrintTheHeaderBeforeWarnings(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeFile(t, filepath.Join(dir, "lib", "composer.json"), []byte(`{"name": "acme/lib", "version": "1.0.0", "license": "MIT"}`))
	writeFile(t, filepath.Join(dir, "composer.json"), []byte(`{"name": "acme/app", "license": "MIT", "description": "An app",
		"repositories": [{"packagist.org": false}, {"type": "path", "url": "lib"}], "require": {"acme/lib": "^1.0"},
		"scripts": {"greet": "echo hello"}}`))
	if r := runApp(t, []string{"update"}, inDir(dir), withEnv("COMPOSER_DISABLE_NETWORK", "1")); r.code != 0 {
		t.Fatalf("update: code %d\n%s", r.code, r.stderr)
	}
	for _, args := range [][]string{
		{"list"}, {"help", "install"}, {"validate"}, {"check-platform-reqs"}, {"audit"}, {"config", "--list"},
		{"run-script", "--list"}, {"run-script", "greet"}, {"dump-autoload"}, {"show"}, {"install"},
	} {
		r := runApp(t, args, inDir(dir), withTerminals(), withOneStream(), withEnv("TERM", "xterm-256color"), withEnv("COMPOSER_DISABLE_NETWORK", "1"))
		got := ansi.Strip(r.stdout)
		first := strings.TrimSpace(strings.TrimLeft(got, " \r\n"))
		first, _, _ = strings.Cut(first, "\n")
		if !strings.HasPrefix(strings.ToLower(first), "pico ") {
			t.Errorf("%v must start with Pico's header, got %q:\n%s", args, first, got)
		}
		if n := strings.Count(got, "acme/app has no version"); n != 1 {
			t.Errorf("%v must show the version warning once, got %d:\n%s", args, n, got)
		}
	}
}
