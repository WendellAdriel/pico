package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// Decision 0016: these commands draw Pico's layout on a color terminal and keep Composer's output when piped.
func TestCommandsDrawPicosLayoutOnAColorTerminal(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeFile(t, filepath.Join(dir, "composer.json"), []byte(`{"name": "acme/app", "version": "1.0.0", "license": "MIT",
		"repositories": [{"packagist.org": false}],
		"scripts": {"greet": "echo hello", "post-update-cmd": ["echo one", "echo two"]},
		"scripts-descriptions": {"greet": "Says hello"}}`))
	if r := runApp(t, []string{"update"}, inDir(dir), withEnv("COMPOSER_DISABLE_NETWORK", "1")); r.code != 0 {
		t.Fatalf("update: code %d\n%s", r.code, r.stderr)
	}
	terminal := []runOption{inDir(dir), withTerminals(), withOneStream(), withEnv("TERM", "xterm-256color"), withEnv("COMPOSER_DISABLE_NETWORK", "1")}
	for _, test := range []struct {
		args []string
		want []string
	}{
		{[]string{"run-script", "--list"}, []string{"pico  run-script  composer.json · 1 script", "Scripts", "greet            Says hello", "Event hooks", "post-update-cmd  2 commands", "› pico run-script greet"}},
		{[]string{"run-script", "greet"}, []string{"pico  run-script  greet", "✓ greet finished  ·  "}},
		{[]string{"dump-autoload", "-o"}, []string{"pico  dump-autoload  vendor/autoload.php", "Autoloader", "mode          optimized", "✓ Autoloader generated"}},
		{[]string{"policy", "add-source", "my-list", "url", "https://example.org/one.json"}, []string{"pico  policy  add-source", "my-list", "+  url  https://example.org/one.json", "Source added to policy my-list"}},
		{[]string{"completion", "bash"}, []string{"pico  completion  bash", "Load completion in bash", `eval "$(pico completion bash)"`}},
	} {
		r := runApp(t, test.args, terminal...)
		got := ansi.Strip(r.stdout)
		for _, want := range test.want {
			if r.code != 0 || !strings.Contains(got, want) {
				t.Errorf("%v: code %d, want %q in:\n%s", test.args, r.code, want, got)
			}
		}
	}
	// --format keeps Composer's output on a terminal too, its info line on stderr included.
	if r := runApp(t, []string{"check-platform-reqs", "--lock", "--format=json"}, terminal...); !strings.Contains(ansi.Strip(r.stdout), "Checking platform requirements using the lock file") {
		t.Errorf("check-platform-reqs --format=json lost Composer's info line:\n%s", ansi.Strip(r.stdout))
	}
	// A script's name is known only after plugins load: the header names the script, not what was typed.
	if r := runApp(t, []string{"gre"}, terminal...); !strings.HasPrefix(strings.TrimLeft(ansi.Strip(r.stdout), "\n"), "  pico  greet\n") {
		t.Errorf("an abbreviated script must get the script's header:\n%s", ansi.Strip(r.stdout))
	}
	if r := runApp(t, []string{"nosuchcommand"}, terminal...); r.code == 0 || strings.Contains(ansi.Strip(r.stdout), "pico  nosuchcommand") {
		t.Errorf("an unknown command gets no header: code %d\n%s", r.code, ansi.Strip(r.stdout))
	}
	if r := runApp(t, []string{"completion", "bash"}, inDir(dir)); !strings.Contains(r.stdout, "complete -F _sf_pico pico") {
		t.Errorf("piped completion must print the script:\n%s", r.stdout)
	}
}

func TestInitDrawsTheNewManifest(t *testing.T) {
	dir := t.TempDir()
	r := runApp(t, []string{"init", "--name", "acme/new", "--no-interaction"}, inDir(dir), withTerminals(), withOneStream(), withEnv("TERM", "xterm-256color"))
	got := ansi.Strip(r.stdout)
	for _, want := range []string{"pico  init  pico.yaml", "╭─ pico.yaml", "name: acme/new", "Created pico.yaml", "› pico require vendor/package"} {
		if r.code != 0 || !strings.Contains(got, want) {
			t.Errorf("init: code %d, want %q in:\n%s", r.code, want, got)
		}
	}
}
