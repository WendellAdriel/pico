package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

const thingPatch = `--- a/src/Thing.php
+++ b/src/Thing.php
@@ -1,3 +1,3 @@
 <?php
 namespace Acme\Lib;
-class Thing {}
+class Thing { public $patched = true; }
`

// patchedProject is a locked project whose root package patches acme/lib with patches/thing.patch.
func patchedProject(t *testing.T) string {
	t.Helper()
	dir := installProject(t, map[string]any{
		"extra": map[string]any{"patches": map[string]any{"acme/lib": map[string]any{"Mark the thing": "patches/thing.patch"}}},
	}, "library")
	writeFile(t, filepath.Join(dir, "patches", "thing.patch"), []byte(thingPatch))
	return dir
}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// boxText is an error box's text on one line.
func boxText(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "│", "")), " ")
}

func installedNames(t *testing.T, dir string) []string {
	t.Helper()
	var installed struct {
		Packages []struct{ Name string } `json:"packages"`
	}
	if err := json.Unmarshal([]byte(readText(t, filepath.Join(dir, "vendor", "composer", "installed.json"))), &installed); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range installed.Packages {
		names = append(names, p.Name)
	}
	return names
}

// Without the plugin, Pico still applies the patches the root package defines; an edited patch file is
// applied again on the next install, and removing the definition restores the package's own files.
func TestInstallFollowsPatchChanges(t *testing.T) {
	dir := patchedProject(t)
	home := t.TempDir()
	// The same environment every run, so a no-op install could be replayed from its record.
	install := func() result {
		return runApp(t, []string{"install"}, inDir(dir), withEnv("PICO_STORE_DIR", filepath.Join(home, "store")),
			withEnv("HOME", home), withEnv("COMPOSER_HOME", home))
	}
	thing := filepath.Join(dir, "vendor", "acme", "lib", "src", "Thing.php")
	if r := install(); r.code != 0 || !strings.Contains(r.stdout, "  - Patching acme/lib") {
		t.Fatalf("install: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if !strings.Contains(readText(t, thing), "$patched = true") {
		t.Fatalf("not patched:\n%s", readText(t, thing))
	}

	writeFile(t, filepath.Join(dir, "patches", "thing.patch"), []byte(strings.Replace(thingPatch, "true", "false", 1)))
	if r := install(); r.code != 0 || !strings.Contains(r.stdout, "  - Patching acme/lib") {
		t.Fatalf("install after the edit: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if !strings.Contains(readText(t, thing), "$patched = false") {
		t.Fatalf("the edited patch is not applied:\n%s", readText(t, thing))
	}
	if r := install(); r.code != 0 || strings.Contains(r.stdout+r.stderr, "Patching") {
		t.Fatalf("a warm install patched again: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	install()
	writeFile(t, filepath.Join(dir, "patches", "thing.patch"), []byte(thingPatch))
	if r := install(); r.code != 0 || !strings.Contains(readText(t, thing), "$patched = true") {
		t.Fatalf("a patch edited after a no-op install is not applied: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}

	writeFile(t, filepath.Join(dir, "patches.lock.json"), []byte(`{"_hash": "", "patches": []}`))
	manifest := strings.Replace(readText(t, filepath.Join(dir, "composer.json")), `"Mark the thing": "patches/thing.patch"`, ``, 1)
	writeFile(t, filepath.Join(dir, "composer.json"), []byte(manifest))
	if r := install(); r.code != 0 {
		t.Fatalf("install without patches: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if got := readText(t, thing); got != "<?php\nnamespace Acme\\Lib;\nclass Thing {}\n" {
		t.Fatalf("the patch stayed:\n%s", got)
	}
}

// A frozen install accepts a patches.lock.json that matches, and fails with exit code 4 rather than
// rewrite one that no longer matches the patches.
func TestFrozenInstallKeepsThePatchesLock(t *testing.T) {
	dir := patchedProject(t)
	store := withEnv("PICO_STORE_DIR", t.TempDir())
	if r := runApp(t, []string{"install"}, inDir(dir), store); r.code != 0 {
		t.Fatalf("install: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if r := runApp(t, []string{"install", "--frozen"}, inDir(dir), store); r.code != 0 {
		t.Fatalf("frozen install: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	locked := readText(t, filepath.Join(dir, "patches.lock.json"))

	writeFile(t, filepath.Join(dir, "patches", "thing.patch"), []byte(strings.Replace(thingPatch, "true", "false", 1)))
	r := runApp(t, []string{"install", "--frozen"}, inDir(dir), store)
	if r.code != 4 || !strings.Contains(boxText(r.stderr), "patches.lock.json") || strings.Contains(r.stdout+r.stderr, "Updating it") {
		t.Fatalf("frozen install after the edit: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if got := readText(t, filepath.Join(dir, "patches.lock.json")); got != locked {
		t.Errorf("patches.lock.json was rewritten:\n%s", got)
	}
}

// A patch that does not apply stops the install with the patch and package named, and the package is
// neither in vendor/ nor recorded as installed.
func TestFailedPatchLeavesNothingInstalled(t *testing.T) {
	dir := patchedProject(t)
	writeFile(t, filepath.Join(dir, "patches", "thing.patch"), []byte(strings.Replace(thingPatch, "-class Thing {}", "-class Other {}", 1)))
	r := runApp(t, []string{"install"}, inDir(dir))
	if r.code != 1 || !strings.Contains(boxText(r.stderr), "No available patcher was able to apply patch patches/thing.patch to acme/lib") {
		t.Fatalf("code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "vendor", "acme", "lib")); !os.IsNotExist(err) {
		t.Errorf("vendor/acme/lib exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "vendor", "composer", "installed.json")); err == nil {
		if names := installedNames(t, dir); len(names) > 0 {
			t.Errorf("installed.json records %v", names)
		}
	}
}

// When a patch no longer applies, reinstall stops and leaves the package installed and patched as it was.
func TestFailedPatchKeepsTheReinstalledPackage(t *testing.T) {
	dir := patchedProject(t)
	if r := runApp(t, []string{"install"}, inDir(dir)); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	thing := filepath.Join(dir, "vendor", "acme", "lib", "src", "Thing.php")
	patched := readText(t, thing)
	writeFile(t, filepath.Join(dir, "patches", "thing.patch"), []byte(strings.Replace(thingPatch, "-class Thing {}", "-class Other {}", 1)))
	r := runApp(t, []string{"reinstall", "acme/lib"}, inDir(dir))
	if r.code != 1 || !strings.Contains(boxText(r.stderr), "No available patcher was able to apply patch patches/thing.patch to acme/lib") {
		t.Fatalf("code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if got, err := os.ReadFile(thing); err != nil || string(got) != patched {
		t.Errorf("Thing.php is %q, %v", got, err)
	}
	if names := installedNames(t, dir); !slices.Contains(names, "acme/lib") {
		t.Errorf("installed.json records %v", names)
	}
	if _, err := os.Stat(filepath.Join(dir, "vendor", "composer", ".pico-held")); !os.IsNotExist(err) {
		t.Errorf("held files remain: %v", err)
	}
}

// Even when the store links files into projects, a patched package gets private copies: the patch never
// reaches the store or another project that uses the same package.
func TestPatchesStayOutOfTheStore(t *testing.T) {
	store, hardlink := withEnv("PICO_STORE_DIR", t.TempDir()), withEnv("PICO_STORE_MODE", "hardlink")
	plain := installProject(t, nil, "library")
	if r := runApp(t, []string{"install"}, inDir(plain), store, hardlink); r.code != 0 {
		t.Fatalf("plain install: code %d\n%s", r.code, r.stderr)
	}
	patched := patchedProject(t)
	if r := runApp(t, []string{"install"}, inDir(patched), store, hardlink); r.code != 0 {
		t.Fatalf("patched install: code %d\n%s", r.code, r.stderr)
	}
	if !strings.Contains(readText(t, filepath.Join(patched, "vendor", "acme", "lib", "src", "Thing.php")), "$patched") {
		t.Fatal("not patched")
	}
	if got := readText(t, filepath.Join(plain, "vendor", "acme", "lib", "src", "Thing.php")); strings.Contains(got, "$patched") {
		t.Fatalf("the other project's file changed:\n%s", got)
	}
	// Files the patch leaves alone are private copies too, so later edits cannot reach the store.
	linked, err := os.Stat(filepath.Join(plain, "vendor", "acme", "lib", "composer.json"))
	if err != nil {
		t.Fatal(err)
	}
	private, err := os.Stat(filepath.Join(patched, "vendor", "acme", "lib", "composer.json"))
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(linked, private) {
		t.Error("the patched package links the store's composer.json")
	}
	again := installProject(t, nil, "library")
	if r := runApp(t, []string{"install"}, inDir(again), store, hardlink); r.code != 0 {
		t.Fatalf("second plain install: code %d\n%s", r.code, r.stderr)
	}
	if got := readText(t, filepath.Join(again, "vendor", "acme", "lib", "src", "Thing.php")); strings.Contains(got, "$patched") {
		t.Fatalf("the store holds the patched file:\n%s", got)
	}
}

// pico patch copies the package to edit; patch-commit saves the edits as a patch in patches.json, which
// the next install keeps applying.
func TestPatchRoundTrip(t *testing.T) {
	dir := installProject(t, nil, "library")
	store := withEnv("PICO_STORE_DIR", t.TempDir())
	if r := runApp(t, []string{"install"}, inDir(dir), store); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	r := runApp(t, []string{"patch", "acme/lib"}, inDir(dir), store)
	if r.code != 0 || !strings.Contains(r.stderr, "pico patch-commit vendor/.pico/patch/acme/lib") {
		t.Fatalf("patch: code %d\n%s", r.code, r.stderr)
	}
	edit := filepath.Join(dir, "vendor", ".pico", "patch", "acme", "lib")
	writeFile(t, filepath.Join(edit, "src", "Thing.php"), []byte("<?php\nnamespace Acme\\Lib;\nclass Thing { const EDITED = 1; }\n"))
	writeFile(t, filepath.Join(edit, "NOTES.md"), []byte("new file\n"))
	if r := runApp(t, []string{"patch", "acme/lib"}, inDir(dir), store); r.code != 1 || !strings.Contains(boxText(r.stderr), "already being edited") {
		t.Fatalf("a second patch: code %d\n%s", r.code, r.stderr)
	}

	r = runApp(t, []string{"patch-commit", "vendor/.pico/patch/acme/lib"}, inDir(dir), store)
	if r.code != 0 {
		t.Fatalf("patch-commit: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	patch := readText(t, filepath.Join(dir, "patches", "acme-lib.patch"))
	if !strings.Contains(patch, "+class Thing { const EDITED = 1; }") || !strings.Contains(patch, "+++ b/NOTES.md") {
		t.Errorf("patch:\n%s", patch)
	}
	if got := readText(t, filepath.Join(dir, "patches.json")); got != "{\n    \"patches\": {\n        \"acme/lib\": {\n            \"Changes made with pico patch\": \"patches/acme-lib.patch\"\n        }\n    }\n}\n" {
		t.Errorf("patches.json:\n%s", got)
	}
	if !strings.Contains(readText(t, filepath.Join(dir, "vendor", "acme", "lib", "src", "Thing.php")), "EDITED") || readText(t, filepath.Join(dir, "vendor", "acme", "lib", "NOTES.md")) != "new file\n" {
		t.Error("the package does not have the edits")
	}
	if _, err := os.Stat(filepath.Join(dir, "vendor", ".pico", "patch")); !os.IsNotExist(err) {
		t.Errorf("the edit folder is left: %v", err)
	}
	if r := runApp(t, []string{"patch-commit", "vendor/acme/lib"}, inDir(dir), store); r.code != 1 || !strings.Contains(boxText(r.stderr), "is not a folder that pico patch made") {
		t.Errorf("patch-commit on another folder: code %d\n%s", r.code, r.stderr)
	}

	if err := os.RemoveAll(filepath.Join(dir, "vendor")); err != nil {
		t.Fatal(err)
	}
	if r := runApp(t, []string{"install"}, inDir(dir), store); r.code != 0 || !strings.Contains(readText(t, filepath.Join(dir, "vendor", "acme", "lib", "src", "Thing.php")), "EDITED") {
		t.Fatalf("a fresh install lost the patch: code %d\n%s", r.code, r.stderr)
	}
}

// gitLib is a git repository holding acme/lib, and the commit it is on.
func gitLib(t *testing.T, thing string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "src", "Thing.php"), []byte(thing))
	writeFile(t, filepath.Join(dir, "composer.json"), []byte(`{"name": "acme/lib"}`))
	runGit(t, dir, "init", "-q", "-b", "main")
	return dir, gitCommit(t, dir)
}

// gitCommit commits every file in dir and returns the commit.
func gitCommit(t *testing.T, dir string) string {
	t.Helper()
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "commit")
	return strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD"))
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(context.Background(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput() // #nosec G204 -- fixed test commands.
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// Pico's own patches on a git checkout are not local changes: the package updates and goes away without
// asking about them.
func TestPatchedCheckoutUpdatesAndRemoves(t *testing.T) {
	const thing = "<?php\nnamespace Acme\\Lib;\nclass Thing {}\n"
	lib, first := gitLib(t, thing)
	manifest := func(reference string) []byte {
		data, _ := json.Marshal(map[string]any{
			"repositories": []any{map[string]any{"packagist.org": false}, map[string]any{"type": "package", "package": map[string]any{
				"name": "acme/lib", "version": "dev-main", "source": map[string]any{"type": "git", "url": lib, "reference": reference}}}},
			"require":           map[string]any{"acme/lib": "dev-main"},
			"minimum-stability": "dev",
			"extra":             map[string]any{"patches": map[string]any{"acme/lib": map[string]any{"Mark the thing": "patches/thing.patch"}}},
		})
		return data
	}
	dir := t.TempDir()
	t.Chdir(dir)
	writeFile(t, filepath.Join(dir, "patches", "thing.patch"), []byte(thingPatch))
	writeFile(t, filepath.Join(dir, "composer.json"), manifest(first))
	if r := runApp(t, []string{"update"}, inDir(dir)); r.code != 0 || !strings.Contains(r.stdout, "  - Patching acme/lib") {
		t.Fatalf("update: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}

	writeFile(t, filepath.Join(lib, "README"), []byte("new\n"))
	writeFile(t, filepath.Join(dir, "composer.json"), manifest(gitCommit(t, lib)))
	if r := runApp(t, []string{"update", "--no-interaction"}, inDir(dir)); r.code != 0 {
		t.Fatalf("update to the new commit: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if !strings.Contains(readText(t, filepath.Join(dir, "vendor", "acme", "lib", "src", "Thing.php")), "$patched = true") {
		t.Error("the updated checkout is not patched")
	}
	if r := runApp(t, []string{"remove", "acme/lib", "--no-interaction"}, inDir(dir)); r.code != 0 {
		t.Fatalf("remove: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "vendor", "acme", "lib")); !os.IsNotExist(err) {
		t.Errorf("vendor/acme/lib is still there: %v", err)
	}
}

// Root patches apply before the ones dependencies define, so pico patch warns that an edit made on top
// of a dependency's patch may not apply.
func TestPatchWarnsAboutDependencyPatches(t *testing.T) {
	dir := installProject(t, nil, "library")
	store := withEnv("PICO_STORE_DIR", t.TempDir())
	if r := runApp(t, []string{"install"}, inDir(dir), store); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	writeFile(t, filepath.Join(dir, "patches.lock.json"), []byte(`{"_hash": "", "patches": {"acme/lib": [{"package": "acme/lib", "description": "Fix", "url": "fix.patch", "extra": {"provenance": "dependency:acme/other"}}]}}`))
	r := runApp(t, []string{"patch", "acme/lib"}, inDir(dir), store)
	if r.code != 0 || !strings.Contains(oneLine(r.stderr), "acme/lib also gets patches defined by acme/other") {
		t.Fatalf("patch: code %d\n%s", r.code, r.stderr)
	}
}

func TestPatchCommandsDrawStepsOnAColorTerminal(t *testing.T) {
	dir := installProject(t, nil, "library")
	options := []runOption{inDir(dir), withEnv("PICO_STORE_DIR", t.TempDir()), withTerminals(), withEnv("TERM", "xterm-256color")}
	if r := runApp(t, []string{"install"}, options...); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	r := runApp(t, []string{"patch", "acme/lib"}, options...)
	patch := ansi.Strip(r.stderr)
	if r.code != 0 || !strings.Contains(patch, "✓ Copied acme/lib to vendor/.pico/patch/acme/lib") || !strings.Contains(patch, "› pico patch-commit vendor/.pico/patch/acme/lib") {
		t.Fatalf("patch: code %d\n%s", r.code, patch)
	}
	writeFile(t, filepath.Join(dir, "vendor", ".pico", "patch", "acme", "lib", "NOTES.md"), []byte("new file\n"))
	r = runApp(t, []string{"patch-commit", "vendor/.pico/patch/acme/lib"}, options...)
	commit := ansi.Strip(r.stderr)
	if r.code != 0 || !strings.Contains(commit, "✓ Patch written to patches/acme-lib.patch") || strings.Contains(commit, "Wrote ") || !strings.Contains(commit, "✓ Patch applied") {
		t.Fatalf("patch-commit: code %d\n%s", r.code, commit)
	}
}
