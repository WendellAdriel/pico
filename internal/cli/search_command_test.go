package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestSearchOutsideAProjectUsesTheGlobalRepositories(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(home, "config.json"), []byte(`{"repositories": [{"packagist.org": false}, {"type": "package", "package": [
		{"name": "acme/http", "version": "1.0.0", "description": "An HTTP client"},
		{"name": "acme/old", "version": "1.0.0", "description": "An old http layer", "abandoned": "acme/http"}
	]}]}`))
	r := runApp(t, []string{"search", "http"}, inDir(dir), withEnv("COMPOSER_HOME", home))
	if r.code != 0 || r.stdout != "acme/http An HTTP client\nacme/old  ! Abandoned ! An old http layer\n" {
		t.Fatalf("search: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	r = runApp(t, []string{"search", "http"}, inDir(dir), withEnv("COMPOSER_HOME", home), withTerminals(), withEnv("TERM", "xterm-256color"))
	got := ansi.Strip(r.stdout)
	for _, want := range []string{"pico  search  http", "╭─ Results", "acme/http             An HTTP client", "acme/old   abandoned  An old http layer", "2 packages match http"} {
		if !strings.Contains(got, want) {
			t.Errorf("search lacks %q:\n%s", want, got)
		}
	}
}
