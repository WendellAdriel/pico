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

// config --global --convert creates auth.yaml beside config.yaml, its preview masks every secret, and from
// then on credentials go to auth.yaml and reach auth.json. An outside change to auth.json is merged back
// with a card that names hosts, never secrets, and a broken auth.yaml leaves auth.json as it is.
func TestGlobalAuthYAML(t *testing.T) {
	t.Chdir(t.TempDir())
	home := t.TempDir()
	writeFile(t, filepath.Join(home, "config.json"), []byte(`{"config": {"sort-packages": true}}`))
	writeFile(t, filepath.Join(home, "auth.json"), []byte(`{"github-oauth": {"github.com": "ghp_abcdef123456"}, "gitlab-oauth": {},
		"http-basic": {"repo.example.org": {"username": "deploy", "password": "s3cret-pass"}}}`))
	env := []runOption{withEnv("COMPOSER_HOME", home), withEnv("COMPOSER_DATA_DIR", t.TempDir())}
	drawn := append(env, withTerminals(), withOneStream(), withEnv("TERM", "xterm-256color"), withEnv("COLUMNS", "200"))

	r := runApp(t, []string{"config", "--global", "--convert"}, drawn...)
	got := ansi.Strip(r.stdout)
	for _, want := range []string{"╭─ config.yaml ", "╭─ auth.yaml ", "username: deploy", "password: •••••", "github-token: •••••", "Created config.yaml and auth.yaml",
		"Only you can read auth.yaml (mode 0600)"} {
		if r.code != 0 || !strings.Contains(got, want) {
			t.Fatalf("code %d, want %q in:\n%s", r.code, want, got)
		}
	}
	if strings.Contains(got, "s3cret") || strings.Contains(got, "ghp_") {
		t.Errorf("the preview shows a secret:\n%s", got)
	}
	if strings.Contains(got, "••••••") {
		t.Errorf("the preview masks with six dots, the config cards with five:\n%s", got)
	}
	r = runApp(t, []string{"config", "--global", "--convert"}, env...)
	if r.code != 1 || !strings.Contains(r.stderr, home+"/config.yaml and "+home+"/auth.yaml already exist.") {
		t.Errorf("nothing to convert: code %d\n%s", r.code, r.stderr)
	}

	r = runApp(t, []string{"config", "--global", "bearer.api.example.org", "tok-123"}, env...)
	if r.code != 0 || !strings.Contains(r.stderr, "api.example.org in "+home+"/auth.yaml") {
		t.Fatalf("code %d, stderr:\n%s", r.code, r.stderr)
	}
	if yaml := string(readTestFile(t, filepath.Join(home, "auth.yaml"))); !strings.Contains(yaml, "api.example.org:\n  bearer: tok-123") {
		t.Errorf("auth.yaml:\n%s", yaml)
	}
	if json := string(readTestFile(t, filepath.Join(home, "auth.json"))); !strings.Contains(json, `"api.example.org": "tok-123"`) {
		t.Errorf("auth.json:\n%s", json)
	}

	// Composer adds a token to auth.json.
	authJSON := filepath.Join(home, "auth.json")
	writeFile(t, authJSON, []byte(strings.Replace(string(readTestFile(t, authJSON)), `"github.com": "ghp_abcdef123456"`,
		`"github.com": "ghp_abcdef123456", "github.example.org": "ghp_other999"`, 1)))
	r = runApp(t, []string{"config", "--global", "--list"}, drawn...)
	if got := ansi.Strip(r.stdout); !strings.Contains(got, "Merged auth.json into auth.yaml") || !strings.Contains(got, "the credentials for github.example.org.") ||
		strings.Contains(got, "ghp_other999") {
		t.Errorf("want the merge card without secrets in:\n%s", got)
	}
	if yaml := string(readTestFile(t, filepath.Join(home, "auth.yaml"))); !strings.Contains(yaml, "github.example.org:\n  github-token: ghp_other999") {
		t.Errorf("auth.yaml misses the merged token:\n%s", yaml)
	}

	before := readTestFile(t, authJSON)
	writeFile(t, filepath.Join(home, "auth.yaml"), []byte("repo.example.org:\n  username: deploy\n"))
	r = runApp(t, []string{"config", "--global", "sort-packages"}, drawn...)
	if got := ansi.Strip(r.stdout); r.code != 0 || !strings.Contains(got, "auth.yaml has an error") || !strings.Contains(got, "repo.example.org needs password too") {
		t.Errorf("code %d, want the broken auth.yaml warning in:\n%s", r.code, got)
	}
	if string(readTestFile(t, authJSON)) != string(before) {
		t.Error("a broken auth.yaml changed auth.json")
	}
}

// The piped convert prints one line per file it created, and a home without auth.json gets config.yaml only.
func TestGlobalConvertPiped(t *testing.T) {
	t.Chdir(t.TempDir())
	home := t.TempDir()
	env := []runOption{withEnv("COMPOSER_HOME", home), withEnv("COMPOSER_DATA_DIR", t.TempDir())}
	r := runApp(t, []string{"config", "--global", "--convert"}, env...)
	if r.code != 0 || r.stderr != "Created "+home+"/config.yaml from config.json.\n" {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
	writeFile(t, filepath.Join(home, "auth.json"), []byte(`{"bearer": {"api.example.org": "tok"}}`))
	r = runApp(t, []string{"config", "--global", "--convert"}, env...)
	if r.code != 0 || r.stderr != "Created "+home+"/auth.yaml from auth.json.\n" {
		t.Errorf("code %d, stderr %q", r.code, r.stderr)
	}
}

// An auth.json auth.yaml cannot hold stays the source: --convert still creates config.yaml, and a
// credential write that cannot reach auth.json fails instead of confirming.
func TestGlobalAuthJSONItCannotHold(t *testing.T) {
	t.Chdir(t.TempDir())
	home := t.TempDir()
	authJSON := filepath.Join(home, "auth.json")
	env := []runOption{withEnv("COMPOSER_HOME", home), withEnv("COMPOSER_DATA_DIR", t.TempDir())}
	writeFile(t, authJSON, []byte(`{"github-oauth": {"github.com": "t"}, "gitlab-domains": ["g.example.org"]}`))
	r := runApp(t, []string{"config", "--global", "--convert"}, env...)
	if r.code != 0 || r.stderr != "Created "+home+"/config.yaml from config.json.\nauth.json: gitlab-domains is not a credential setting\n" {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}

	writeFile(t, authJSON, []byte(`{"github-oauth": {"github.com": "t"}}`))
	if r = runApp(t, []string{"config", "--global", "--convert"}, env...); r.code != 0 {
		t.Fatalf("code %d, stderr %q", r.code, r.stderr)
	}
	edited := []byte(`{"github-oauth": {"github.com": "t"}, "http-basic": {"x.org": {"username": "u", "password": null}}}`)
	writeFile(t, authJSON, edited)
	r = runApp(t, []string{"config", "--global", "--unset", "github-oauth.github.com"}, env...)
	if r.code != 1 || strings.Contains(r.stderr, "Removed credentials") || !strings.Contains(r.stderr, "http-basic.x.org") {
		t.Errorf("code %d, stderr %q", r.code, r.stderr)
	}
	if string(readTestFile(t, authJSON)) != string(edited) {
		t.Error("auth.json changed")
	}
}
