package cli

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// A failing pre-update-cmd stops require and remove, which put composer.json and the lock files back
// as they were and exit with the script's code.
func TestRequireAndRemoveRestoreFilesWhenTheyStop(t *testing.T) {
	scripts := map[string]any{"scripts": map[string]any{"pre-update-cmd": "exit 3"}}
	tests := []struct {
		args    []string
		message string
	}{
		{[]string{"remove", "acme/lib"}, "Removal failed, reverting ./composer.json to its original content."},
		{[]string{"add", "acme/lib:1.0.*"}, "Installation failed, reverting ./composer.json and ./composer.lock to their original content."},
	}
	for _, test := range tests {
		t.Run(test.args[0], func(t *testing.T) {
			dir := installProject(t, scripts, "library")
			before := map[string]string{}
			for _, name := range []string{"composer.json", "composer.lock"} {
				before[name] = string(readTestFile(t, filepath.Join(dir, name)))
			}
			r := runApp(t, test.args, inDir(dir))
			if r.code != 3 || !strings.Contains(oneLine(r.stderr), test.message) || !strings.Contains(oneLine(r.stderr), "pre-update-cmd") {
				t.Fatalf("code %d\n%s", r.code, r.stderr)
			}
			for name, contents := range before {
				if after := string(readTestFile(t, filepath.Join(dir, name))); after != contents {
					t.Errorf("%s changed:\n%s", name, after)
				}
			}
			for _, name := range []string{"pico.lock", "pico.config.yaml", "vendor"} {
				if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
					t.Errorf("%s was written", name)
				}
			}
		})
	}
}

// As in Composer, remove keeps the new composer.json when the update fails after writing the locks, so
// the manifest and the locks stay in step.
func TestRemoveKeepsComposerJSONWhenTheInstallFails(t *testing.T) {
	lib := map[string]any{"name": "acme/lib", "version": "1.0.0", "dist": map[string]any{"type": "zip", "url": "dist/lib.zip"}}
	meta := map[string]any{"name": "acme/meta", "version": "1.0.0", "type": "metapackage"}
	dir := installProject(t, map[string]any{
		"repositories": []any{map[string]any{"packagist.org": false}, map[string]any{"type": "package", "package": []any{lib, meta}}},
		"require":      map[string]any{"acme/lib": "^1.0", "acme/meta": "^1.0"},
	}, "library")
	if r := runApp(t, []string{"update", "--no-install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("update: code %d\n%s", r.code, r.stderr)
	}
	// The install after the update then fails to download acme/lib.
	if err := os.Remove(filepath.Join(dir, "dist", "lib.zip")); err != nil {
		t.Fatal(err)
	}
	r := runApp(t, []string{"remove", "acme/meta"}, inDir(dir))
	if r.code == 0 || strings.Contains(r.stderr, "reverting") {
		t.Fatalf("code %d\n%s", r.code, r.stderr)
	}
	if manifest := string(readTestFile(t, filepath.Join(dir, "composer.json"))); strings.Contains(manifest, `"acme/meta": "^1.0"`) {
		t.Errorf("composer.json was reverted:\n%s", manifest)
	}
	if contents := string(readTestFile(t, filepath.Join(dir, "pico.lock"))); strings.Contains(contents, "acme/meta") {
		t.Errorf("pico.lock still has acme/meta:\n%s", contents)
	}
}

// A requirement without a constraint gets the recommended one after the update, and the lock files
// record the final composer.json, so a frozen install accepts them.
func TestRequireRecordsTheGuessedConstraintInTheLock(t *testing.T) {
	dir := installProject(t, map[string]any{"require": map[string]any{"acme/lib": "*"}, "config": map[string]any{"sort-packages": true}}, "library")
	if r := runApp(t, []string{"require", "acme/lib"}, inDir(dir)); r.code != 0 || !strings.Contains(r.stderr, "Using version ^1.0 for acme/lib") {
		t.Fatalf("code %d\n%s", r.code, r.stderr)
	}
	composerJSON := readTestFile(t, filepath.Join(dir, "composer.json"))
	if !strings.Contains(oneLine(string(composerJSON)), `"acme/lib": "^1.0"`) {
		t.Fatalf("composer.json does not require ^1.0:\n%s", composerJSON)
	}
	hash, err := lock.ContentHash(composerJSON)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"composer.lock", "pico.lock"} {
		if contents := string(readTestFile(t, filepath.Join(dir, name))); !strings.Contains(contents, hash) {
			t.Errorf("%s does not have the content hash %s:\n%s", name, hash, contents)
		}
	}
	if r := runApp(t, []string{"install", "--frozen"}, inDir(dir)); r.code != 0 {
		t.Fatalf("frozen install: code %d\n%s", r.code, r.stderr)
	}
}

// Without PHP, only config.platform describes the platform, so require still picks a version.
func TestRequireWorksWithoutPHP(t *testing.T) {
	dir := installProject(t, map[string]any{}, "library")
	r := runApp(t, []string{"require", "acme/lib"}, inDir(dir), withEnv("PHP_BINARY", filepath.Join(dir, "no-php")))
	if r.code != 0 || !strings.Contains(r.stderr, "Using version ^1.0 for acme/lib") {
		t.Fatalf("code %d\n%s", r.code, r.stderr)
	}
}

// On a terminal the chosen constraint is a step before the audit report, although Composer only finds it
// after the update, so its line follows the audit when piped.
func TestRequireShowsTheChosenConstraintBeforeTheAudit(t *testing.T) {
	dir := installProject(t, map[string]any{}, "library")
	r := runApp(t, []string{"require", "acme/lib"}, inDir(dir), withTerminals(), withOneStream(), withEnv("TERM", "xterm-256color"), withEnv("COLUMNS", "100"))
	got := ui.StripANSI(r.stdout)
	step, audit := strings.Index(got, "Using ^1.0 for acme/lib"), strings.Index(got, "Audit")
	if r.code != 0 || step < 0 || audit < step || strings.Contains(got, "Using version") {
		t.Errorf("code %d, want the constraint step before the audit, in Pico's words:\n%s", r.code, got)
	}
}

// remove drops the allow-plugins entries named like the removed package, or the whole setting when
// nothing else is left in it.
func TestRemoveDropsItsAllowPluginsEntries(t *testing.T) {
	tests := []struct {
		name  string
		allow map[string]any
		want  any
	}{
		{"one of several", map[string]any{"acme/lib": true, "other/plugin": true}, `{"other\/plugin":true}`},
		{"the only one", map[string]any{"acme/lib": true}, nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := installProject(t, map[string]any{"config": map[string]any{"allow-plugins": test.allow}}, "library")
			if r := runApp(t, []string{"remove", "acme/lib"}, inDir(dir)); r.code != 0 {
				t.Fatalf("code %d\n%s", r.code, r.stderr)
			}
			manifest, err := phpjson.DecodeString(string(readTestFile(t, filepath.Join(dir, "composer.json"))), true)
			if err != nil {
				t.Fatal(err)
			}
			got := phpjson.Path(manifest, "config", "allow-plugins")
			if test.want == nil {
				if got != nil {
					t.Errorf("allow-plugins is still %v", got)
				}
				return
			}
			if encoded := phpjson.MustEncode(got, 0); encoded != test.want {
				t.Errorf("allow-plugins is %s, want %s", encoded, test.want)
			}
		})
	}
}

// pico.lock's integrity value belongs to the locked version, so an update to another version does not
// check the new files against it.
func TestUpdateToAnotherVersionIgnoresTheOldIntegrity(t *testing.T) {
	libV1 := map[string]any{"name": "acme/lib", "version": "1.0.0", "dist": map[string]any{"type": "zip", "url": "dist/lib.zip"}}
	libV2 := map[string]any{"name": "acme/lib", "version": "2.0.0", "dist": map[string]any{"type": "zip", "url": "dist/lib2.zip"}}
	dir := installProject(t, map[string]any{
		"repositories": []any{map[string]any{"packagist.org": false}, map[string]any{"type": "package", "package": []any{libV1, libV2}}},
	}, "library")
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	f, err := w.Create("src/Thing.php")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte("<?php\nnamespace Acme\\Lib;\nclass Thing { const V = 2; }\n"))
	// A second top-level entry keeps src/ in place, as a lone top-level folder is stripped.
	if f, err = w.Create("composer.json"); err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte(`{"name": "acme/lib"}`))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "dist", "lib2.zip"), archive.Bytes())
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	if r := runApp(t, []string{"require", "acme/lib:^2.0"}, inDir(dir)); r.code != 0 {
		t.Fatalf("require: code %d\n%s", r.code, r.stderr)
	}
	if got := string(readTestFile(t, filepath.Join(dir, "vendor", "acme", "lib", "src", "Thing.php"))); !strings.Contains(got, "V = 2") {
		t.Errorf("vendor has:\n%s", got)
	}
}

// require in an empty folder creates composer.json, so its cards name that file, not pico.yaml.
func TestRequireInAnEmptyFolderNamesTheFileItCreated(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(`{"config": {"repositories": {"packagist.org": false}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	r := runApp(t, []string{"require", "acme/missing:^1"}, withTerminals(), withEnv("TERM", "xterm-256color"), withEnv("COMPOSER_HOME", home))
	if !strings.Contains(r.stderr, "composer.json requires acme/missing") || strings.Contains(r.stderr, "pico.yaml") {
		t.Errorf("exit %d:\n%s", r.code, r.stderr)
	}
}
