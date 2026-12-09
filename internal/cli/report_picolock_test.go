package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/fsutil"
)

// Parity cases always install with Composer, so these run the report commands on a project Pico
// installed, which has pico.lock and no composer.lock.
func TestReportsReadAPicoLockProject(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	lib := filepath.Join(dir, "lib")
	writeFile(t, filepath.Join(lib, "composer.json"), []byte(`{"name": "acme/lib", "version": "1.0.0", "license": "MIT",
		"description": "A library", "suggest": {"acme/cache": "Faster lookups"}}`))
	writeFile(t, filepath.Join(dir, "composer.json"), []byte(`{"name": "acme/app", "version": "1.0.0", "license": "MIT",
		"repositories": [{"packagist.org": false}, {"type": "path", "url": "lib"}], "require": {"acme/lib": "^1.0"}}`))
	if r := runApp(t, []string{"update"}, inDir(dir)); r.code != 0 {
		t.Fatalf("update: code %d\n%s", r.code, r.stderr)
	}
	if fsutil.Exists(filepath.Join(dir, "composer.lock")) {
		t.Fatal("the project must have pico.lock only")
	}

	if r := runApp(t, []string{"suggests"}, inDir(dir)); !strings.Contains(r.stdout, "acme/cache: Faster lookups") {
		t.Errorf("suggests lost the locked package's suggestions: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if r := runApp(t, []string{"licenses", "--locked"}, inDir(dir)); !strings.Contains(r.stdout, "acme/lib 1.0.0   MIT") {
		t.Errorf("licenses --locked lost the locked package's license:\n%s%s", r.stdout, r.stderr)
	}
	r := runApp(t, []string{"diagnose"}, inDir(dir), withEnv("COMPOSER_DISABLE_NETWORK", "1"))
	if strings.Contains(r.stdout, "composer.lock") || r.code == 2 {
		t.Errorf("diagnose must not check a composer.lock the project does not have: code %d\n%s", r.code, r.stdout)
	}
}

// Decision 0016: on a color terminal every report starts with Pico's header, or for about with the banner,
// and shows its results in framed panels, while piped output keeps Composer's text.
func TestReportsDrawPicosDesignOnAColorTerminal(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	lib := filepath.Join(dir, "lib")
	writeFile(t, filepath.Join(lib, "composer.json"), []byte(`{"name": "acme/lib", "version": "1.0.0", "license": "MIT",
		"description": "A library", "suggest": {"acme/cache": "Faster lookups"}, "funding": [{"type": "github", "url": "https://github.com/acme"}]}`))
	writeFile(t, filepath.Join(dir, "composer.json"), []byte(`{"name": "acme/app", "version": "1.0.0", "license": "MIT",
		"repositories": [{"packagist.org": false}, {"type": "path", "url": "lib"}], "require": {"acme/lib": "^1.0"}}`))
	if r := runApp(t, []string{"update"}, inDir(dir)); r.code != 0 {
		t.Fatalf("update: code %d\n%s", r.code, r.stderr)
	}
	for _, args := range [][]string{{"show"}, {"depends", "acme/lib"}, {"licenses"}, {"fund"}, {"suggests"}, {"search", "lib"}, {"diagnose"}, {"about"}} {
		r := runApp(t, args, inDir(dir), withTerminals(), withEnv("TERM", "xterm-256color"), withEnv("COMPOSER_DISABLE_NETWORK", "1"))
		got := ansi.Strip(r.stdout)
		if args[0] == "about" {
			if !strings.Contains(got, "v1.2.3  ·  picophp.dev") || strings.Contains(got, "pico  about") {
				t.Errorf("about must start with the banner instead of the header:\n%s", got)
			}
		} else if first := strings.TrimSpace(strings.SplitN(strings.TrimLeft(got, "\n"), "\n", 2)[0]); !strings.HasPrefix(first, "pico  "+args[0]) {
			t.Errorf("%v must start with Pico's header, got %q:\n%s", args, first, got)
		}
		if !strings.Contains(got, "╭─") {
			t.Errorf("%v must frame its results:\n%s", args, got)
		}
		if piped := runApp(t, args, inDir(dir), withEnv("COMPOSER_DISABLE_NETWORK", "1")); strings.Contains(piped.stdout, "╭─") || strings.Contains(piped.stdout, "pico  ") {
			t.Errorf("piped %v must keep Composer's text:\n%s", args, piped.stdout)
		}
	}
}
