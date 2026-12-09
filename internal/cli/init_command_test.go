package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/manifest"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// #nosec G101 -- test values, not real credentials.
const credentialsManifest = `{
    "require": {"php": "^8.2", "laravel/framework": "^11.0"},
    "config": {
        "sort-packages": true,
        "http-basic": {"nova.laravel.com": {"username": "me@example.com", "password": "s3cr3t-pass"}},
        "bearer": {"repo.example.com": "s3cr3t-token"}
    },
    "name": "acme/app"
}
`

func TestInitConvertsComposerJSON(t *testing.T) {
	dir := t.TempDir()
	original := `{"name": "acme/app", "require": {"php": "^8.2", "ext-intl": "*", "acme/lib": "^1.0"}, "autoload": {"psr-4": {"App\\": "app/"}}}` + "\n"
	writeFile(t, filepath.Join(dir, "composer.json"), []byte(original))
	writeFile(t, filepath.Join(dir, "composer.lock"), []byte("{}\n"))
	r := runApp(t, []string{"init"}, inDir(dir))
	if r.code != 0 || !strings.Contains(r.stderr, "pico.yaml") {
		t.Fatalf("code %d\n%s", r.code, r.stderr)
	}
	yaml := string(readTestFile(t, filepath.Join(dir, "pico.yaml")))
	if want := "name: acme/app\n\nphp: ^8.2\nextensions: [intl]\n\ndependencies:\n  acme/lib: ^1.0\n\nautoload:\n  App\\: app/\n"; yaml != want {
		t.Errorf("pico.yaml\n got %q\nwant %q", yaml, want)
	}
	generated := readTestFile(t, filepath.Join(dir, "composer.json"))
	if want, _ := manifest.ToJSON([]byte(yaml)); string(generated) != string(want) {
		t.Errorf("composer.json is not the generated file:\n%s", generated)
	}
	a, _ := lock.ContentHash([]byte(original))
	b, _ := lock.ContentHash(generated)
	if a != b {
		t.Error("the content hash changed")
	}
	if config := string(readTestFile(t, filepath.Join(dir, "pico.config.yaml"))); !strings.Contains(config, "composer-lock: true\n") {
		t.Errorf("pico.config.yaml:\n%s", config)
	}
	if r := runApp(t, []string{"validate", "--no-check-publish"}, inDir(dir)); strings.Contains(r.stderr, "by hand") {
		t.Errorf("the converted composer.json counts as a hand edit:\n%s", r.stderr)
	}
}

// An empty "require": {} stays an object, so the converted project still passes schema validation.
func TestInitConvertsAnEmptyRequire(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "composer.json"), []byte(`{"name": "acme/app", "description": "App", "license": "MIT", "require": {}}`+"\n"))
	if r := runApp(t, []string{"init", "-n"}, inDir(dir)); r.code != 0 {
		t.Fatalf("code %d\n%s", r.code, r.stderr)
	}
	if yaml := string(readTestFile(t, filepath.Join(dir, "pico.yaml"))); !strings.Contains(yaml, "dependencies: {}\n") {
		t.Errorf("pico.yaml:\n%s", yaml)
	}
	if generated := string(readTestFile(t, filepath.Join(dir, "composer.json"))); !strings.Contains(generated, `"require": {}`) {
		t.Errorf("composer.json:\n%s", generated)
	}
	if r := runApp(t, []string{"validate", filepath.Join(dir, "composer.json")}, inDir(dir)); r.code != 0 {
		t.Errorf("validate: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestInitMovesCredentials(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "composer.json"), []byte(credentialsManifest))
	writeFile(t, filepath.Join(dir, ".gitignore"), []byte("/vendor/"))
	r := runApp(t, []string{"init"}, inDir(dir))
	if r.code != 0 {
		t.Fatalf("code %d\n%s", r.code, r.stderr)
	}
	for _, secret := range []string{"s3cr3t-pass", "s3cr3t-token"} {
		if strings.Contains(r.stdout+r.stderr, secret) {
			t.Errorf("init printed %q", secret)
		}
		for _, name := range []string{"pico.yaml", "composer.json"} {
			if strings.Contains(string(readTestFile(t, filepath.Join(dir, name))), secret) {
				t.Errorf("%s still holds %q", name, secret)
			}
		}
	}
	auth := readTestFile(t, filepath.Join(dir, "pico.auth.yaml"))
	want := "# Credentials for this project. Never commit this file.\nnova.laravel.com:\n  username: me@example.com\n  password: s3cr3t-pass\nrepo.example.com:\n  bearer: s3cr3t-token\n"
	if string(auth) != want {
		t.Errorf("pico.auth.yaml\n got %q\nwant %q", auth, want)
	}
	if info, err := os.Stat(filepath.Join(dir, "pico.auth.yaml")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("pico.auth.yaml mode: %v", err)
	}
	if ignore := string(readTestFile(t, filepath.Join(dir, ".gitignore"))); ignore != "/vendor/\n/pico.auth.yaml\n" {
		t.Errorf(".gitignore: %q", ignore)
	}
	a, _ := lock.ContentHash([]byte(credentialsManifest))
	b, _ := lock.ContentHash(readTestFile(t, filepath.Join(dir, "composer.json")))
	if a != b {
		t.Error("the content hash changed")
	}
	config, _ := phpjson.Parse(readTestFile(t, filepath.Join(dir, "composer.json")))
	if !strings.Contains(string(phpjson.EncodePretty(config)), `"sort-packages": true`) {
		t.Error("the other config settings were lost")
	}
}

func TestInitRefuses(t *testing.T) {
	dir := yamlProject(t)
	r := runApp(t, []string{"init"}, inDir(dir))
	if r.code != 1 || !strings.Contains(r.stderr, "pico.yaml already exists") {
		t.Errorf("pico.yaml exists: code %d\n%s", r.code, r.stderr)
	}
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install: %s", r.stderr)
	}
	before := readTestFile(t, filepath.Join(dir, "pico.yaml"))
	writeFile(t, filepath.Join(dir, "pico.yaml"), []byte("name: acme/other\n"))
	if r := runApp(t, []string{"init", "--force"}, inDir(dir)); r.code != 0 {
		t.Fatalf("--force: code %d\n%s", r.code, r.stderr)
	}
	if got := readTestFile(t, filepath.Join(dir, "pico.yaml")); string(got) != string(before) {
		t.Errorf("--force did not convert composer.json again:\n%s", got)
	}
	other := t.TempDir()
	writeFile(t, filepath.Join(other, "composer.json"), []byte(`{"name": "acme/app"}`))
	if r := runApp(t, []string{"init", "--name", "acme/x"}, inDir(other)); r.code != 1 || !strings.Contains(r.stderr, "composer.json already exists") {
		t.Errorf("options with composer.json: code %d\n%s", r.code, r.stderr)
	}

	// A conversion that fails writes nothing, so no copy of the credentials is left behind.
	failing := t.TempDir()
	writeFile(t, filepath.Join(failing, "composer.json"), []byte(`{"name": "acme/x", "php": "custom", "config": {"github-oauth": {"github.com": "tok"}}}`))
	if r := runApp(t, []string{"init"}, inDir(failing)); r.code != 1 || !strings.Contains(r.stderr, `top-level "php" key`) {
		t.Errorf("unconvertible composer.json: code %d\n%s", r.code, r.stderr)
	}
	for _, name := range []string{"pico.yaml", "pico.auth.yaml", ".gitignore", "pico.config.yaml"} {
		if _, err := os.Stat(filepath.Join(failing, name)); err == nil {
			t.Errorf("a failed init wrote %s", name)
		}
	}
}
