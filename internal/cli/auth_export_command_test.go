package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// authExportProject changes into a project whose pico.auth.yaml holds a password and a token.
func authExportProject(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	writeFile(t, filepath.Join(dir, "composer.json"), []byte(`{"name": "acme/app", "version": "1.0.0"}`))
	writeFile(t, filepath.Join(dir, "pico.auth.yaml"), []byte("repo.example.org:\n  username: deploy\n  password: '0123'\ngithub.com:\n  github-token: ghp_secret\n"))
	writeFile(t, filepath.Join(dir, ".gitignore"), []byte("/vendor/"))
	return dir
}

// auth-export writes Composer's auth.json for the owner only, adds it to .gitignore, and Pico then reads
// pico.auth.yaml without warning about auth.json.
func TestAuthExportWritesAuthJSON(t *testing.T) {
	dir := authExportProject(t)
	r := runApp(t, []string{"auth-export"}, inDir(dir))
	if r.code != 0 || r.stderr != "Wrote auth.json from pico.auth.yaml (2 credentials).\nAdded auth.json to .gitignore.\n" {
		t.Fatalf("code %d, stderr:\n%s", r.code, r.stderr)
	}
	want := "{\n    \"http-basic\": {\n        \"repo.example.org\": {\n            \"username\": \"deploy\",\n            \"password\": \"0123\"\n        }\n    },\n" +
		"    \"github-oauth\": {\n        \"github.com\": \"ghp_secret\"\n    }\n}\n"
	if got := string(readTestFile(t, filepath.Join(dir, "auth.json"))); got != want {
		t.Errorf("auth.json:\n%s\nwant:\n%s", got, want)
	}
	if info, err := os.Stat(filepath.Join(dir, "auth.json")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("auth.json mode %v, %v", info.Mode().Perm(), err)
	}
	if got := string(readTestFile(t, filepath.Join(dir, ".gitignore"))); got != "/vendor/\n/auth.json\n" {
		t.Errorf(".gitignore:\n%s", got)
	}
	if r := runApp(t, []string{"validate"}, inDir(dir)); strings.Contains(r.stderr, "auth.json") {
		t.Errorf("an exported auth.json must not be reported:\n%s", r.stderr)
	}
	writeFile(t, filepath.Join(dir, "pico.auth.yaml"), []byte("github.com:\n  github-token: ghp_new\n"))
	if r := runApp(t, []string{"validate"}, inDir(dir)); !strings.Contains(r.stderr, "Ignoring "+dir+"/auth.json") {
		t.Errorf("an outdated auth.json must be reported:\n%s", r.stderr)
	}
}

// On a color terminal auth-export lists the credentials without any secret.
func TestAuthExportHidesSecrets(t *testing.T) {
	dir := authExportProject(t)
	r := runApp(t, []string{"auth-export"}, inDir(dir), withTerminals(), withOneStream(), withEnv("TERM", "xterm-256color"), withEnv("COLUMNS", "120"))
	got := ansi.Strip(r.stdout)
	for _, want := range []string{"pico  auth-export  pico.auth.yaml → auth.json", "repo.example.org  http-basic    user deploy, password hidden",
		"github.com        github-oauth  token hidden", "Wrote auth.json"} {
		if r.code != 0 || !strings.Contains(got, want) {
			t.Errorf("code %d, want %q in:\n%s", r.code, want, got)
		}
	}
	if strings.Contains(got, "0123") || strings.Contains(got, "ghp_secret") {
		t.Errorf("a secret was printed:\n%s", got)
	}
}

// auth-export refuses to drop credentials that only auth.json holds.
func TestAuthExportKeepsCredentialsOnlyAuthJSONHas(t *testing.T) {
	dir := authExportProject(t)
	before := `{"bearer": {"example.org": "token"}}`
	writeFile(t, filepath.Join(dir, "auth.json"), []byte(before))
	r := runApp(t, []string{"auth-export"}, inDir(dir))
	if r.code != 1 || !strings.Contains(r.stderr, "auth.json has credentials that pico.auth.yaml lacks: bearer for example.org.") {
		t.Errorf("code %d, stderr:\n%s", r.code, r.stderr)
	}
	if got := string(readTestFile(t, filepath.Join(dir, "auth.json"))); got != before {
		t.Errorf("auth.json changed:\n%s", got)
	}
}
