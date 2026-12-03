package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// config --global --convert writes config.yaml; later outside edits to config.json are merged back with a
// card on a color terminal, silently when piped, and Pico's own config writes never show the card. The hash
// of the config.json Pico writes is kept in data-dir, here from COMPOSER_DATA_DIR, never in the store.
func TestGlobalConfigYAML(t *testing.T) {
	t.Chdir(t.TempDir())
	home, dataDir, storeDir := t.TempDir(), t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(home, "config.json"), []byte(`{"config": {"sort-packages": true}}`))
	env := []runOption{withEnv("COMPOSER_HOME", home), withEnv("COMPOSER_DATA_DIR", dataDir), withEnv("PICO_STORE_DIR", storeDir)}
	drawn := append(env, withTerminals(), withOneStream(), withEnv("TERM", "xterm-256color"), withEnv("COLUMNS", "200"))

	r := runApp(t, []string{"config", "--global", "--convert"}, drawn...)
	got := ansi.Strip(r.stdout)
	for _, want := range []string{"pico  config  --global --convert · " + home, "sort-packages: true", "Created config.yaml"} {
		if r.code != 0 || !strings.Contains(got, want) {
			t.Fatalf("code %d, want %q in:\n%s", r.code, want, got)
		}
	}
	if records, _ := filepath.Glob(filepath.Join(dataDir, "pico", "manifests", "*")); len(records) != 1 {
		t.Errorf("want one config.json record in data-dir, got %v", records)
	}
	if records, _ := filepath.Glob(filepath.Join(storeDir, "manifests", "*")); len(records) != 0 {
		t.Errorf("the store holds a config.json record: %v", records)
	}
	if r := runApp(t, []string{"config", "--global", "--convert"}, env...); r.code != 1 || !strings.Contains(r.stderr, "config.yaml already exists") {
		t.Errorf("a second convert: code %d, %s", r.code, r.stderr)
	}

	if r := runApp(t, []string{"config", "--global", "process-timeout", "900"}, drawn...); r.code != 0 ||
		!strings.Contains(string(readTestFile(t, filepath.Join(home, "config.yaml"))), "process-timeout: 900") {
		t.Fatalf("code %d, config.yaml misses Pico's own write:\n%s", r.code, readTestFile(t, filepath.Join(home, "config.yaml")))
	}
	if r := runApp(t, []string{"config", "--global", "--list"}, drawn...); strings.Contains(r.stdout, "Merged") {
		t.Errorf("Pico's own write was reported as an outside change:\n%s", ansi.Strip(r.stdout))
	}

	json := filepath.Join(home, "config.json")
	writeFile(t, json, []byte(strings.Replace(string(readTestFile(t, json)), `"sort-packages": true`, `"sort-packages": false`, 1)))
	r = runApp(t, []string{"config", "--global", "sort-packages"}, env...)
	if r.code != 0 || r.stdout != "false\n" || r.stderr != "" {
		t.Errorf("piped: code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	if got := string(readTestFile(t, filepath.Join(home, "config.yaml"))); !strings.Contains(got, "sort-packages: false") {
		t.Errorf("config.yaml misses the outside edit:\n%s", got)
	}
	writeFile(t, json, []byte(strings.Replace(string(readTestFile(t, json)), `"sort-packages": false`, `"sort-packages": true`, 1)))
	r = runApp(t, []string{"config", "--global", "--list"}, drawn...)
	if got := ansi.Strip(r.stdout); !strings.Contains(got, "Merged config.json into config.yaml") || !strings.Contains(got, "or an edit): sort-packages.") {
		t.Errorf("want the merge card in:\n%s", got)
	}
}
