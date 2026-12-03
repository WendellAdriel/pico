package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// A repository whose VCS program is not installed fails with a card naming the tool on a color
// terminal, and with Composer's sentence when piped.
func TestMissingVCSToolInPicoWords(t *testing.T) {
	project := t.TempDir()
	writeFile(t, filepath.Join(project, "composer.json"), []byte(`{"repositories": [{"packagist.org": false},
		{"type": "svn", "url": "file:///nowhere/repo"}], "require": {"acme/lib": "*"}}`))
	t.Chdir(project)
	noTools := withEnv("PATH", t.TempDir())
	terminal := ansi.Strip(runApp(t, []string{"update"}, noTools, withTerminals(), withEnv("TERM", "xterm-256color")).stderr)
	if !strings.Contains(terminal, "╭─ ✗ svn is not installed") || !strings.Contains(terminal, "Install Subversion") || strings.Contains(terminal, "svn was not found") {
		t.Errorf("on a terminal:\n%s", terminal)
	}
	plain := runApp(t, []string{"update"}, noTools, withEnv("COLUMNS", "200"))
	want := "Failed to load file:///nowhere/repo, svn was not found, check that it is installed and in your PATH env."
	if plain.code == 0 || !strings.Contains(plain.stderr, want) || strings.Contains(plain.stderr, "is not installed") {
		t.Errorf("piped, exit %d:\n%s", plain.code, plain.stderr)
	}
}
