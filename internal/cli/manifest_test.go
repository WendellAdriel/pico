package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/manifest"
)

// yamlProject turns an install project into one whose manifest is pico.yaml, without composer.json.
func yamlProject(t *testing.T) string {
	t.Helper()
	return yamlProjectWith(t, nil)
}

func yamlProjectWith(t *testing.T, extra map[string]any) string {
	t.Helper()
	dir := installProject(t, extra, "library")
	yaml, err := manifest.ToYAML(readTestFile(t, filepath.Join(dir, "composer.json")))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "pico.yaml"), yaml)
	if err := os.Remove(filepath.Join(dir, "composer.json")); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestYAMLManifestGeneratesComposerJSON(t *testing.T) {
	dir := yamlProject(t)
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	generated := readTestFile(t, filepath.Join(dir, "composer.json"))
	want, _ := manifest.ToJSON(readTestFile(t, filepath.Join(dir, "pico.yaml")))
	if !bytes.Equal(generated, want) {
		t.Errorf("composer.json is not the one pico.yaml generates:\n%s", generated)
	}
	picoLock, err := lock.ParsePicoLock(readTestFile(t, filepath.Join(dir, "pico.lock")))
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := lock.ContentHash(generated)
	if picoLock.ComposerJSON != lock.Digest(generated) || picoLock.ContentHash != hash {
		t.Errorf("pico.lock records %q and %q, want %q and %q", picoLock.ComposerJSON, picoLock.ContentHash, lock.Digest(generated), hash)
	}

	// Editing pico.yaml regenerates composer.json; deleting composer.json does too.
	writeFile(t, filepath.Join(dir, "pico.yaml"), append([]byte("description: An app.\n"), readTestFile(t, filepath.Join(dir, "pico.yaml"))...))
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 || strings.Contains(r.stderr, "by hand") {
		t.Fatalf("install after a pico.yaml edit: code %d\n%s", r.code, r.stderr)
	}
	if !strings.Contains(string(readTestFile(t, filepath.Join(dir, "composer.json"))), `"description": "An app."`) {
		t.Error("composer.json was not regenerated")
	}
	if err := os.Remove(filepath.Join(dir, "composer.json")); err != nil {
		t.Fatal(err)
	}
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install without composer.json: code %d\n%s", r.code, r.stderr)
	}
}

func TestPicoYAMLScriptsRunAsCommands(t *testing.T) {
	dir := yamlProjectWith(t, map[string]any{
		"scripts":              map[string]any{"greet": "echo hi > greeted.txt"},
		"scripts-descriptions": map[string]any{"greet": "Writes a greeting"},
		"scripts-aliases":      map[string]any{"greet": []string{"hello"}},
	})
	if r := runApp(t, []string{"hello"}, inDir(dir)); r.code != 0 {
		t.Fatalf("hello: code %d\n%s", r.code, r.stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "greeted.txt")); err != nil {
		t.Errorf("the greet script did not run: %v", err)
	}
	r := runApp(t, []string{"run-script", "--list"}, inDir(dir))
	if r.code != 0 || !regexp.MustCompile(`greet +Writes a greeting`).MatchString(r.stdout) {
		t.Errorf("run-script --list: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestHandEditedComposerJSONStops(t *testing.T) {
	dir := yamlProject(t)
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	edited := bytes.Replace(readTestFile(t, filepath.Join(dir, "composer.json")), []byte(`"^1.0"`), []byte(`"^1.1"`), 1)
	writeFile(t, filepath.Join(dir, "composer.json"), edited)
	picoLock := readTestFile(t, filepath.Join(dir, "pico.lock"))
	for _, args := range [][]string{{"install"}, {"update"}, {"validate"}, {"show"}} {
		r := runApp(t, args, inDir(dir))
		if r.code != 1 || !strings.Contains(r.stderr, "composer.json was edited by hand") || !strings.Contains(r.stderr, "pico init --force") {
			t.Errorf("%v: code %d\n%s", args, r.code, r.stderr)
		}
	}
	if !bytes.Equal(readTestFile(t, filepath.Join(dir, "composer.json")), edited) || !bytes.Equal(readTestFile(t, filepath.Join(dir, "pico.lock")), picoLock) {
		t.Error("a stopped command changed composer.json or pico.lock")
	}
}

// Before any pico.lock exists, the local record still tells Pico's own composer.json from a hand edit.
func TestPicoYAMLEditBeforeTheFirstLock(t *testing.T) {
	dir := yamlProject(t)
	if err := os.Remove(filepath.Join(dir, "composer.lock")); err != nil {
		t.Fatal(err)
	}
	runApp(t, []string{"validate"}, inDir(dir))
	writeFile(t, filepath.Join(dir, "pico.yaml"), append([]byte("description: An app.\n"), readTestFile(t, filepath.Join(dir, "pico.yaml"))...))
	if r := runApp(t, []string{"validate"}, inDir(dir)); strings.Contains(r.stderr, "by hand") {
		t.Fatalf("a pico.yaml edit counted as a hand edit:\n%s", r.stderr)
	}
}

// A project without pico.lock, such as a library, whose composer.json already matches pico.yaml (a fresh
// clone, or after deleting the lock) can still edit pico.yaml.
func TestPicoYAMLEditWithoutALock(t *testing.T) {
	dir := yamlProject(t)
	store := withEnv("PICO_STORE_DIR", t.TempDir())
	if r := runApp(t, []string{"install"}, inDir(dir), store); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	for _, name := range []string{"pico.lock", "composer.lock"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	clone := withEnv("PICO_STORE_DIR", t.TempDir())
	runApp(t, []string{"validate"}, inDir(dir), clone)
	path := filepath.Join(dir, "pico.yaml")
	writeFile(t, path, append([]byte("description: An app.\n"), readTestFile(t, path)...))
	if r := runApp(t, []string{"validate"}, inDir(dir), clone); strings.Contains(r.stderr, "by hand") {
		t.Fatalf("a pico.yaml edit counted as a hand edit:\n%s", r.stderr)
	}
}

// On a fresh clone of a project that commits no pico.lock, git's unchanged composer.json counts as the
// generated file, so a pico.yaml edit made before any Pico command works. An uncommitted edit still stops.
func TestPicoYAMLEditOnAFreshClone(t *testing.T) {
	dir := yamlProject(t)
	path := withEnv("PATH", os.Getenv("PATH"))
	runApp(t, []string{"validate"}, inDir(dir), path, withEnv("PICO_STORE_DIR", t.TempDir()))
	if err := os.Remove(filepath.Join(dir, "composer.lock")); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "-qm", "init"}} {
		if out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil { // #nosec G204 -- fixed git arguments on a test folder.
			t.Skipf("git %v: %v %s", args, err, out)
		}
	}
	yaml := filepath.Join(dir, "pico.yaml")
	writeFile(t, yaml, append([]byte("description: An app.\n"), readTestFile(t, yaml)...))
	if r := runApp(t, []string{"validate"}, inDir(dir), path, withEnv("PICO_STORE_DIR", t.TempDir())); strings.Contains(r.stderr, "by hand") {
		t.Fatalf("a pico.yaml edit on a fresh clone counted as a hand edit:\n%s", r.stderr)
	}
	edited := bytes.Replace(readTestFile(t, filepath.Join(dir, "composer.json")), []byte("An app."), []byte("Edited."), 1)
	writeFile(t, filepath.Join(dir, "composer.json"), edited)
	if r := runApp(t, []string{"validate"}, inDir(dir), path, withEnv("PICO_STORE_DIR", t.TempDir())); !strings.Contains(r.stderr, "by hand") {
		t.Errorf("an uncommitted composer.json edit did not stop:\n%s", r.stderr)
	}
}

// With COMPOSER naming another YAML manifest, pico config names that file in its confirmation.
func TestConfigNamesTheYAMLManifestCOMPOSERSelects(t *testing.T) {
	dir := yamlProject(t)
	if err := os.Rename(filepath.Join(dir, "pico.yaml"), filepath.Join(dir, "other.yaml")); err != nil {
		t.Fatal(err)
	}
	r := runApp(t, []string{"config", "sort-packages", "true"}, inDir(dir), withEnv("COMPOSER", "other.yaml"))
	if r.code != 0 || !strings.Contains(r.stderr, "in ./other.yaml") || !strings.Contains(string(readTestFile(t, filepath.Join(dir, "other.yaml"))), "sort-packages: true") {
		t.Errorf("code %d, stderr %q", r.code, r.stderr)
	}
}

// A Windows checkout with CRLF line endings is still the composer.json Pico generated: Pico leaves it as it
// is, and a later pico.yaml edit, on a machine with no local record, regenerates it.
func TestCRLFComposerJSONIsNotAHandEdit(t *testing.T) {
	dir := yamlProject(t)
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	path := filepath.Join(dir, "composer.json")
	crlf := bytes.ReplaceAll(readTestFile(t, path), []byte("\n"), []byte("\r\n"))
	writeFile(t, path, crlf)
	clone := withEnv("PICO_STORE_DIR", t.TempDir())
	if r := runApp(t, []string{"validate"}, inDir(dir), clone); strings.Contains(r.stderr, "by hand") {
		t.Fatalf("a CRLF checkout counted as a hand edit:\n%s", r.stderr)
	}
	if !bytes.Equal(readTestFile(t, path), crlf) {
		t.Error("Pico rewrote a composer.json that differs only in line endings")
	}
	yaml := filepath.Join(dir, "pico.yaml")
	writeFile(t, yaml, append([]byte("description: An app.\n"), readTestFile(t, yaml)...))
	if r := runApp(t, []string{"validate"}, inDir(dir), withEnv("PICO_STORE_DIR", t.TempDir())); strings.Contains(r.stderr, "by hand") {
		t.Fatalf("a pico.yaml edit over a CRLF checkout counted as a hand edit:\n%s", r.stderr)
	}
}

// A command run from a subdirectory of a pico.yaml project carries its composer.json change into pico.yaml.
func TestCommandsFromASubdirectoryEditPicoYAML(t *testing.T) {
	dir := yamlProject(t)
	runApp(t, []string{"validate"}, inDir(dir)) // Generates composer.json, which the parent lookup finds.
	home := t.TempDir()
	writeFile(t, filepath.Join(home, "config.json"), []byte(`{"config": {"use-parent-dir": true}}`))
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o777); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	cwd := sub
	fromSub := func(e *Env, vars map[string]string) {
		vars["COMPOSER_HOME"], vars["PICO_STORE_DIR"] = home, filepath.Join(home, "store")
		e.Getwd = func() (string, error) { return cwd, nil }
		e.Chdir = func(to string) error {
			cwd = to
			return os.Chdir(to)
		}
	}
	if r := runApp(t, []string{"config", "sort-packages", "true"}, fromSub); r.code != 0 || !strings.Contains(r.stderr, "changing working directory to") {
		t.Fatalf("config from sub: code %d\n%s", r.code, r.stderr)
	}
	if yaml := string(readTestFile(t, filepath.Join(dir, "pico.yaml"))); !strings.Contains(yaml, "  sort-packages: true\n") {
		t.Errorf("pico.yaml lacks the change:\n%s", yaml)
	}
	if r := runApp(t, []string{"validate"}, inDir(dir)); strings.Contains(r.stderr, "by hand") {
		t.Fatalf("composer.json counts as a hand edit:\n%s", r.stderr)
	}
}

// In a pico.yaml project, pico config writes credentials to pico.auth.yaml, readable only by its owner,
// lists them masked, and never echoes them.
func TestConfigCredentialsGoToPicoAuthYAML(t *testing.T) {
	dir := yamlProject(t)
	home := t.TempDir()
	r := runApp(t, []string{"config", "http-basic.repo.example.org", "deploy", "s3cr3t-value"}, inDir(dir), withEnv("COMPOSER_HOME", home))
	if r.code != 0 || !strings.Contains(r.stderr, "pico.auth.yaml") || strings.Contains(r.stderr+r.stdout, "s3cr3t-value") {
		t.Fatalf("code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	r = runApp(t, []string{"config", "bearer.repo.example.org", "tok-value"}, inDir(dir), withEnv("COMPOSER_HOME", home))
	if r.code != 0 {
		t.Fatalf("bearer: code %d, stderr %q", r.code, r.stderr)
	}
	path := filepath.Join(dir, "pico.auth.yaml")
	want := "# Credentials for this project. Never commit this file.\nrepo.example.org:\n  username: deploy\n  password: s3cr3t-value\n  bearer: tok-value\n"
	if got := string(readTestFile(t, path)); got != want {
		t.Errorf("pico.auth.yaml\n got %q\nwant %q", got, want)
	}
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode: %v %v", info.Mode(), err)
	}
	if _, err := os.Stat(filepath.Join(dir, "auth.json")); err == nil {
		t.Error("auth.json was written")
	}
	r = runApp(t, []string{"config", "--list", "--ansi"}, inDir(dir), withEnv("COMPOSER_HOME", home), withEnv("COLUMNS", "120"))
	if out := ansi.Strip(r.stdout); r.code != 0 || !strings.Contains(out, "deploy") || strings.Contains(out, "s3cr3t-value") || strings.Contains(out, "tok-value") {
		t.Errorf("list: code %d\n%s", r.code, out)
	}
	if r := runApp(t, []string{"config", "--unset", "bearer.repo.example.org"}, inDir(dir), withEnv("COMPOSER_HOME", home)); r.code != 0 || strings.Contains(string(readTestFile(t, path)), "tok-value") {
		t.Errorf("unset: code %d, stderr %q", r.code, r.stderr)
	}
}

// require, remove and config change pico.yaml in a pico.yaml project, keep its comments, and leave a
// composer.json the next command accepts as generated.
func TestCommandsEditPicoYAML(t *testing.T) {
	dir := yamlProject(t)
	path := filepath.Join(dir, "pico.yaml")
	writeFile(t, path, append([]byte("# Our app.\n"), readTestFile(t, path)...))
	for _, args := range [][]string{{"remove", "acme/lib"}, {"require", "acme/lib"}, {"config", "sort-packages", "true"}} {
		if r := runApp(t, args, inDir(dir)); r.code != 0 {
			t.Fatalf("%v: code %d\n%s", args, r.code, r.stderr)
		} else if args[0] == "config" && !strings.Contains(r.stderr, "in ./pico.yaml") {
			t.Errorf("config names the wrong file: %q", r.stderr)
		} else if args[0] != "config" && (!strings.Contains(r.stdout+r.stderr, "./pico.yaml has been updated") || strings.Contains(r.stdout+r.stderr, "composer.json has been")) {
			t.Errorf("%s names the wrong file:\n%s%s", args[0], r.stdout, r.stderr)
		}
	}
	yaml := string(readTestFile(t, path))
	for _, want := range []string{"# Our app.\n", "  acme/lib: ^1.0\n", "  sort-packages: true\n"} {
		if !strings.Contains(yaml, want) {
			t.Errorf("pico.yaml lacks %q:\n%s", want, yaml)
		}
	}
	generated, _ := manifest.ToJSON([]byte(yaml))
	current := readTestFile(t, filepath.Join(dir, "composer.json"))
	if !bytes.Equal(current, generated) {
		t.Errorf("composer.json is not the generated file:\n%s", current)
	}
	if digest := lock.ComposerJSONDigest(readTestFile(t, filepath.Join(dir, "pico.lock"))); digest != lock.Digest(current) {
		t.Errorf("pico.lock records %s, composer.json is %s", digest, lock.Digest(current))
	}
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install after the edits: code %d\n%s", r.code, r.stderr)
	}
}

// A teammate who pulls pico.yaml, composer.json and pico.lock has no local record of the generated file,
// and can still edit pico.yaml, because pico.lock records every composer.json Pico writes.
func TestPicoYAMLEditOnAnotherMachine(t *testing.T) {
	dir := yamlProject(t)
	mine := withEnv("PICO_STORE_DIR", t.TempDir())
	for _, args := range [][]string{{"install"}, {"config", "sort-packages", "true"}} {
		if r := runApp(t, args, inDir(dir), mine); r.code != 0 {
			t.Fatalf("%v: code %d\n%s", args, r.code, r.stderr)
		}
	}
	path := filepath.Join(dir, "pico.yaml")
	writeFile(t, path, append([]byte("description: An app.\n"), readTestFile(t, path)...))
	if r := runApp(t, []string{"validate"}, inDir(dir), withEnv("PICO_STORE_DIR", t.TempDir())); r.code != 0 || strings.Contains(r.stderr, "by hand") {
		t.Fatalf("code %d:\n%s", r.code, r.stderr)
	}
}

// validate in a pico.yaml project names pico.yaml and the line of each problem, and a YAML syntax error
// draws a card with its line.
func TestValidatePicoYAML(t *testing.T) {
	dir := yamlProject(t)
	path := filepath.Join(dir, "pico.yaml")
	writeFile(t, path, append(readTestFile(t, path), []byte("\nstability: sometimes\n")...))
	r := runApp(t, []string{"validate", "--no-check-publish", "--no-check-lock"}, inDir(dir))
	if !strings.Contains(r.stderr+r.stdout, "pico.yaml") || !strings.Contains(r.stderr, "minimum-stability") || !regexp.MustCompile(`pico\.yaml line \d+`).MatchString(r.stderr) {
		t.Errorf("code %d\nstdout %s\nstderr %s", r.code, r.stdout, r.stderr)
	}
	writeFile(t, path, []byte("name: acme/app\n  bad: [\n"))
	r = runApp(t, []string{"validate", "--ansi"}, inDir(dir))
	if out := ansi.Strip(r.stderr); r.code != 1 || !strings.Contains(out, "pico.yaml has an error") || !strings.Contains(out, "Line 2") {
		t.Errorf("syntax error: code %d\n%s", r.code, out)
	}
}

// validate warns about credentials written in pico.yaml, which is committed, and init --force moves them.
func TestValidateWarnsAboutCredentialsInPicoYAML(t *testing.T) {
	dir := yamlProject(t)
	path := filepath.Join(dir, "pico.yaml")
	writeFile(t, path, append(readTestFile(t, path), []byte("\nconfig:\n  bearer:\n    repo.test: s3cr3t-token\n")...))
	r := runApp(t, []string{"validate", "--no-check-publish", "--no-check-lock"}, inDir(dir))
	if out := r.stdout + r.stderr; !strings.Contains(out, "config.bearer") || !strings.Contains(out, "pico.auth.yaml") || strings.Contains(out, "s3cr3t-token") {
		t.Errorf("code %d\n%s", r.code, out)
	}
	if r := runApp(t, []string{"init", "--force"}, inDir(dir)); r.code != 0 {
		t.Fatalf("init --force: %s", r.stderr)
	}
	if strings.Contains(string(readTestFile(t, path)), "s3cr3t-token") || !strings.Contains(string(readTestFile(t, filepath.Join(dir, "pico.auth.yaml"))), "s3cr3t-token") {
		t.Error("init --force did not move the credentials")
	}
}

// A require that fails leaves pico.yaml and the composer.json generated from it as they were.
func TestFailedRequireLeavesPicoYAML(t *testing.T) {
	dir := yamlProject(t)
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	before := map[string]string{}
	for _, name := range []string{"pico.yaml", "composer.json", "pico.lock"} {
		before[name] = string(readTestFile(t, filepath.Join(dir, name)))
	}
	if r := runApp(t, []string{"require", "acme/missing"}, inDir(dir)); r.code == 0 {
		t.Fatalf("require of a missing package passed:\n%s", r.stderr)
	}
	for name, contents := range before {
		if after := string(readTestFile(t, filepath.Join(dir, name))); after != contents {
			t.Errorf("%s changed:\n%s", name, after)
		}
	}
}

// show --self reads the manifest pico.yaml generates, so an edit to pico.yaml shows straight away.
func TestShowSelfReadsPicoYAML(t *testing.T) {
	dir := yamlProject(t)
	path := filepath.Join(dir, "pico.yaml")
	writeFile(t, path, append(readTestFile(t, path), []byte("\nkeywords: [from-pico-yaml]\n")...))
	r := runApp(t, []string{"show", "--self"}, inDir(dir))
	if r.code != 0 || !strings.Contains(r.stdout, "from-pico-yaml") {
		t.Errorf("code %d\nstdout:\n%s\nstderr:\n%s", r.code, r.stdout, r.stderr)
	}
}
