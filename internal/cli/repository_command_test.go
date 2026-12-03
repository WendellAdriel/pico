package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// repoProject changes into a project with a vcs and a composer repository, and packagist.org disabled.
func repoProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "composer.json"), []byte(`{
    "repositories": [
        {"name": "acme", "type": "vcs", "url": "https://github.com/acme/foo"},
        {"name": "private", "type": "composer", "url": "https://repo.example.org"},
        {"packagist.org": false}
    ]
}
`))
	t.Chdir(dir)
	return dir
}

func readComposerJSON(t *testing.T, dir string) string {
	t.Helper()
	return string(mustRead(t, filepath.Join(dir, "composer.json")))
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- a test file.
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Piped, repo list prints Composer's lines.
func TestRepositoryListMatchesComposer(t *testing.T) {
	r := runApp(t, []string{"repo", "list"}, inDir(repoProject(t)))
	want := "[acme] vcs https://github.com/acme/foo\n[private] composer https://repo.example.org\n[packagist.org] disabled\n"
	if r.code != 0 || r.stdout != want {
		t.Fatalf("code %d, stdout:\n%s\nwant:\n%s\nstderr: %s", r.code, r.stdout, want, r.stderr)
	}
}

// add --before inserts the repository ahead of the named one and prints nothing.
func TestRepositoryAddBefore(t *testing.T) {
	dir := repoProject(t)
	r := runApp(t, []string{"repo", "add", "baz", "vcs", "https://example.org/baz", "--before", "private"}, inDir(dir))
	if r.code != 0 || r.stdout != "" {
		t.Fatalf("code %d, stdout %q, stderr %s", r.code, r.stdout, r.stderr)
	}
	got := readComposerJSON(t, dir)
	acme, baz, private := strings.Index(got, `"acme"`), strings.Index(got, `"baz"`), strings.Index(got, `"private"`)
	if acme < 0 || baz < acme || private < baz {
		t.Errorf("baz not between acme and private:\n%s", got)
	}
}

// get-url prints the URL alone, and an unknown name fails with Composer's message.
func TestRepositoryGetURL(t *testing.T) {
	dir := repoProject(t)
	r := runApp(t, []string{"repo", "get-url", "acme"}, inDir(dir), withTerminals(), withEnv("TERM", "xterm-256color"))
	if r.code != 0 || ansi.Strip(r.stdout) != "https://github.com/acme/foo\n" {
		t.Fatalf("code %d, stdout %q", r.code, r.stdout)
	}
	r = runApp(t, []string{"repo", "get-url", "nope"}, inDir(dir))
	if r.code == 0 || !strings.Contains(r.stderr, "There is no nope repository defined") {
		t.Errorf("code %d, stderr %s", r.code, r.stderr)
	}
}

// remove packagist.org disables it, and enable takes the flag away again.
func TestRepositoryDisableAndEnablePackagist(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "composer.json"), []byte("{\n}\n"))
	t.Chdir(dir)
	if r := runApp(t, []string{"repo", "disable", "packagist"}, inDir(dir)); r.code != 0 {
		t.Fatalf("disable: code %d, %s", r.code, r.stderr)
	}
	if got := readComposerJSON(t, dir); !strings.Contains(got, `"packagist.org": false`) {
		t.Fatalf("packagist.org not disabled:\n%s", got)
	}
	if r := runApp(t, []string{"repo", "enable", "packagist.org"}, inDir(dir)); r.code != 0 {
		t.Fatalf("enable: code %d, %s", r.code, r.stderr)
	}
	if got := readComposerJSON(t, dir); strings.Contains(got, "packagist") {
		t.Errorf("packagist.org still listed:\n%s", got)
	}
	r := runApp(t, []string{"repo", "disable", "acme"}, inDir(dir))
	if r.code == 0 || !strings.Contains(r.stderr, "Only packagist.org can be enabled/disabled using this command") {
		t.Errorf("code %d, stderr %s", r.code, r.stderr)
	}
}

// On a color terminal repo list draws the repositories in a panel with a summary and a Try card.
func TestRepositoryDrawsTheList(t *testing.T) {
	r := runApp(t, []string{"repo"}, inDir(repoProject(t)), withTerminals(), withOneStream(), withEnv("TERM", "xterm-256color"))
	got := ansi.Strip(r.stdout)
	for _, want := range []string{"pico  repo  composer.json · 2 repositories", "Repositories",
		"acme           vcs       https://github.com/acme/foo", "packagist.org  disabled",
		"2 repositories  ·  packagist.org disabled", "Add a repository", "pico repo add <name> vcs <url>", "pico repo enable packagist.org"} {
		if r.code != 0 || !strings.Contains(got, want) {
			t.Errorf("code %d, want %q in:\n%s", r.code, want, got)
		}
	}
}

// On a color terminal add marks the new repository in the file's list and says where it went.
func TestRepositoryDrawsTheAddition(t *testing.T) {
	r := runApp(t, []string{"repository", "add", "baz", "vcs", "https://example.org/baz", "--before", "acme"}, inDir(repoProject(t)),
		withTerminals(), withOneStream(), withEnv("TERM", "xterm-256color"))
	got := ansi.Strip(r.stdout)
	for _, want := range []string{"pico  repository  add · composer.json", "+  baz            vcs       https://example.org/baz",
		"   acme           vcs       https://github.com/acme/foo", "packagist.org  disabled", "Added repository baz before acme", "Repositories are searched top to bottom.", "pico update"} {
		if r.code != 0 || !strings.Contains(got, want) {
			t.Errorf("code %d, want %q in:\n%s", r.code, want, got)
		}
	}
}

// --global edits the global config.json, creating it, and --file edits the file named.
func TestRepositoryEditsTheGlobalConfigAndAnotherFile(t *testing.T) {
	dir := repoProject(t)
	home := t.TempDir()
	if r := runApp(t, []string{"repo", "add", "corp", "composer", "https://repo.corp.example", "-g"}, inDir(dir), withEnv("COMPOSER_HOME", home)); r.code != 0 {
		t.Fatalf("--global: code %d, %s", r.code, r.stderr)
	}
	global, err := os.ReadFile(filepath.Join(home, "config.json"))
	if err != nil || !strings.Contains(string(global), "https://repo.corp.example") {
		t.Fatalf("global config.json: %v\n%s", err, global)
	}
	writeFile(t, filepath.Join(dir, "other.json"), []byte("{\n}\n"))
	if r := runApp(t, []string{"repo", "add", "zips", "artifact", "dist", "--file", "other.json"}, inDir(dir)); r.code != 0 {
		t.Fatalf("--file: code %d, %s", r.code, r.stderr)
	}
	if other := string(mustRead(t, filepath.Join(dir, "other.json"))); !strings.Contains(other, `"zips"`) {
		t.Errorf("other.json:\n%s", other)
	}
	if strings.Contains(readComposerJSON(t, dir), "zips") || strings.Contains(readComposerJSON(t, dir), "corp") {
		t.Errorf("composer.json changed:\n%s", readComposerJSON(t, dir))
	}
}
