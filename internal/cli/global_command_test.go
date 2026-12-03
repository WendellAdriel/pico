package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// global runs the command in COMPOSER_HOME, creating it, and says so on stderr when piped.
func TestGlobalRunsTheCommandInHome(t *testing.T) {
	project := t.TempDir()
	t.Chdir(project)
	home := filepath.Join(t.TempDir(), "composer")
	r := runApp(t, []string{"global", "repo", "add", "acme", "vcs", "https://example.org/acme"}, withEnv("COMPOSER_HOME", home), withRealChdir())
	if r.code != 0 || !strings.HasPrefix(r.stderr, "Changed current directory to "+home+"\n") {
		t.Fatalf("code %d, stderr:\n%s", r.code, r.stderr)
	}
	if got := string(mustRead(t, filepath.Join(home, "composer.json"))); !strings.Contains(got, "https://example.org/acme") {
		t.Errorf("home composer.json:\n%s", got)
	}
}

// The abbreviation glo works as global, and the COMPOSER variable does not apply in home.
func TestGlobalAbbreviationIgnoresComposerVariable(t *testing.T) {
	project := t.TempDir()
	t.Chdir(project)
	home := filepath.Join(t.TempDir(), "composer")
	r := runApp(t, []string{"glo", "repo", "add", "acme", "vcs", "https://example.org/acme"},
		withEnv("COMPOSER_HOME", home), withRealChdir(), withEnv("COMPOSER", "other.json"))
	if r.code != 0 {
		t.Fatalf("code %d, stderr:\n%s", r.code, r.stderr)
	}
	if got := string(mustRead(t, filepath.Join(home, "composer.json"))); !strings.Contains(got, "acme") {
		t.Errorf("home composer.json:\n%s", got)
	}
}

// On a color terminal one header names the inner command and the home, and the inner command adds none.
func TestGlobalHeaderNamesTheHome(t *testing.T) {
	project := t.TempDir()
	t.Chdir(project)
	home := filepath.Join(t.TempDir(), "composer")
	r := runApp(t, []string{"global", "repo", "add", "acme", "vcs", "https://example.org/acme"}, withEnv("COMPOSER_HOME", home), withRealChdir(),
		withTerminals(), withOneStream(), withEnv("TERM", "xterm-256color"), withEnv("COLUMNS", "200"))
	got := ansi.Strip(r.stdout)
	if r.code != 0 || !strings.Contains(got, "pico  global repo  "+home+" · add acme vcs https://example.org/acme") ||
		strings.Contains(got, "pico  repo") || strings.Contains(got, "Changed current directory") {
		t.Errorf("code %d:\n%s\nstderr: %s", r.code, got, r.stderr)
	}
	if !strings.Contains(got, "Added repository acme") || !strings.Contains(got, "pico global update") {
		t.Errorf("the inner command's layout is missing:\n%s", got)
	}
}

// withRealChdir changes the process's directory, as Pico does, for commands that move into another one.
// The test's t.Chdir puts it back.
func withRealChdir() runOption {
	return func(e *Env, _ map[string]string) {
		e.Chdir, e.Getwd = os.Chdir, os.Getwd
	}
}

// On a color terminal a global require of a package with binaries ends with a card that says to add the
// global bin-dir to PATH, until PATH has it.
func TestGlobalRequireSuggestsTheBinDir(t *testing.T) {
	t.Chdir(t.TempDir())
	tool := t.TempDir()
	writeFile(t, filepath.Join(tool, "composer.json"), []byte(`{"name": "acme/tool", "version": "2.1.0", "bin": ["bin/tool"]}`))
	writeFile(t, filepath.Join(tool, "bin", "tool"), []byte("#!/usr/bin/env php\n<?php echo 'tool';\n"))
	home := filepath.Join(t.TempDir(), "composer")
	writeFile(t, filepath.Join(home, "composer.json"), []byte(`{"repositories": [{"packagist.org": false}, {"type": "path", "url": "`+tool+`", "options": {"symlink": false}}]}`))
	drawn := []runOption{withEnv("COMPOSER_HOME", home), withRealChdir(), withTerminals(), withOneStream(), withEnv("TERM", "xterm-256color"),
		withEnv("COLUMNS", "200"), withEnv("PATH", "/usr/bin")}
	r := runApp(t, []string{"global", "require", "acme/tool", "--no-progress"}, drawn...)
	got := ansi.Strip(r.stdout)
	want := "Add " + home + "/vendor/bin to your PATH to run acme/tool's binaries anywhere."
	if r.code != 0 || !strings.Contains(got, "pico  global require  "+home+" · acme/tool\n\n") || !strings.Contains(got, want) {
		t.Fatalf("code %d, want the header, a blank line and %q in:\n%s", r.code, want, got)
	}
	r = runApp(t, []string{"global", "install"}, append(drawn, withEnv("PATH", home+"/vendor/bin:/usr/bin"))...)
	if got := ansi.Strip(r.stdout); r.code != 0 || strings.Contains(got, "Global binaries") {
		t.Errorf("code %d, the card shows although PATH has the bin-dir:\n%s", r.code, got)
	}
}
