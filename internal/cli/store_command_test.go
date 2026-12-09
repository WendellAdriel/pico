package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// pico store path prints the store directory and creates nothing.
func TestStorePathWritesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")
	r := runApp(t, []string{"store", "path"}, withEnv("PICO_STORE_DIR", dir))
	if r.code != 0 || r.stdout != dir+"\n" {
		t.Fatalf("code %d, stdout %q\n%s", r.code, r.stdout, r.stderr)
	}
	if r := runApp(t, []string{"store", "status"}, withEnv("PICO_STORE_DIR", dir)); r.code != 0 || !strings.Contains(r.stdout, "packages: 0\n") {
		t.Fatalf("status of a missing store: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("path or status created the store")
	}
	if r := runApp(t, []string{"store", "nope"}); r.code == 0 || !strings.Contains(r.stderr, "Unknown store action") {
		t.Errorf("unknown action: code %d\n%s", r.code, r.stderr)
	}
}

// A store filled by an install exports to a file that a fresh store imports, and the project then installs
// offline from that store alone.
func TestStoreExportImportThenOfflineInstall(t *testing.T) {
	dir, requests := offlineProject(t)
	first := withEnv("PICO_STORE_DIR", filepath.Join(t.TempDir(), "store"))
	if r := runApp(t, []string{"install", "--no-scripts", "--no-dev"}, inDir(dir), first); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	if r := runApp(t, []string{"store", "status", "--entries"}, inDir(dir), first); r.code != 0 || !strings.HasPrefix(r.stdout, "acme/lib 1.0.0 sha256-") {
		t.Fatalf("status --entries: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	var status map[string]any
	if r := runApp(t, []string{"store", "status", "--format", "json"}, inDir(dir), first); json.Unmarshal([]byte(r.stdout), &status) != nil || status["packages"] != 1.0 || status["projects"] != 1.0 {
		t.Fatalf("status --format json: %s%s", r.stdout, r.stderr)
	}
	// Through a symlink to the project, export still finds the project's lease.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	export := filepath.Join(t.TempDir(), "store.tar")
	if r := runApp(t, []string{"store", "export", export}, inDir(link), first); r.code != 0 || !strings.Contains(r.stdout, "exported 1 package") {
		t.Fatalf("export: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	// To stdout on a color terminal, only the export reaches stdout.
	r := runApp(t, []string{"store", "export", "-"}, inDir(dir), first, withTerminals(), withEnv("TERM", "xterm-256color"))
	if r.code != 0 || !strings.HasPrefix(r.stdout, "pico-store-export") {
		t.Fatalf("export -: code %d, stdout starts %q\n%s", r.code, r.stdout[:min(len(r.stdout), 40)], r.stderr)
	}
	if r := runApp(t, []string{"store", "export", "x.tar"}, inDir(t.TempDir()), first); r.code != 1 || !strings.Contains(r.stderr, "pass --all") {
		t.Errorf("export outside a project: code %d\n%s", r.code, r.stderr)
	}
	machine := t.TempDir()
	second := []runOption{inDir(dir), withEnv("PICO_STORE_DIR", filepath.Join(machine, "store")), withEnv("COMPOSER_CACHE_DIR", filepath.Join(machine, "cache"))}
	if r := runApp(t, []string{"store", "import", export}, second...); r.code != 0 || !strings.Contains(r.stdout, "imported 1 package: 1 new") {
		t.Fatalf("import: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if err := os.RemoveAll(filepath.Join(dir, "vendor")); err != nil {
		t.Fatal(err)
	}
	requests.Store(0)
	if r := runApp(t, []string{"install", "--frozen", "--offline", "--no-dev", "--no-scripts"}, second...); r.code != 0 || requests.Load() != 0 {
		t.Fatalf("offline install from the imported store: code %d, %d requests\n%s", r.code, requests.Load(), r.stderr)
	}
}

// An install that changes nothing keeps the project's lease, so export still finds its packages and prune
// keeps them. The second install has nothing to do and records it; the third replays that record.
func TestNoOpInstallKeepsTheLease(t *testing.T) {
	dir, _ := offlineProject(t)
	storeDir := withEnv("PICO_STORE_DIR", filepath.Join(t.TempDir(), "store"))
	for range 3 {
		if r := runApp(t, []string{"install", "--no-scripts", "--no-dev"}, inDir(dir), storeDir); r.code != 0 {
			t.Fatalf("install: code %d\n%s", r.code, r.stderr)
		}
	}
	export := filepath.Join(t.TempDir(), "store.tar")
	if r := runApp(t, []string{"store", "export", export}, inDir(dir), storeDir); r.code != 0 || !strings.Contains(r.stdout, "exported 1 package") {
		t.Fatalf("export: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if r := runApp(t, []string{"store", "prune", "--keep=0s"}, inDir(dir), storeDir); r.code != 0 {
		t.Fatalf("prune: code %d\n%s", r.code, r.stderr)
	}
	if r := runApp(t, []string{"store", "status"}, inDir(dir), storeDir); !strings.Contains(r.stdout, "packages: 1\n") {
		t.Errorf("prune removed a package the project uses:\n%s", r.stdout)
	}
}

// Delete names the package by its locked name, refuses one a live project uses, and --force removes it.
func TestStoreDeleteRefusesAPackageInUse(t *testing.T) {
	dir, _ := offlineProject(t)
	storeDir := withEnv("PICO_STORE_DIR", filepath.Join(t.TempDir(), "store"))
	if r := runApp(t, []string{"install", "--no-scripts", "--no-dev"}, inDir(dir), storeDir); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	r := runApp(t, []string{"store", "delete", "acme/lib:1.0.0"}, inDir(dir), storeDir)
	if r.code != 1 || !strings.Contains(r.stderr, "acme/lib 1.0.0 is in use by these projects, nothing was deleted:\n  - "+dir) {
		t.Fatalf("code %d\n%s", r.code, r.stderr)
	}
	drawn := ansi.Strip(runApp(t, []string{"store", "delete", "acme/lib:1.0.0"}, inDir(dir), storeDir, withTerminals(), withEnv("TERM", "xterm-256color")).stderr)
	for _, want := range []string{"✗ acme/lib 1.0.0 is in use", "› pico store delete acme/lib:1.0.0 --force deletes it anyway"} {
		if !strings.Contains(drawn, want) {
			t.Errorf("terminal lacks %q:\n%s", want, drawn)
		}
	}
	if r := runApp(t, []string{"store", "delete", "acme/nope"}, inDir(dir), storeDir); r.code != 1 {
		t.Errorf("unknown package: code %d\n%s", r.code, r.stderr)
	}
	if r := runApp(t, []string{"store", "delete", "acme/lib", "--force"}, inDir(dir), storeDir); r.code != 0 || !strings.HasPrefix(r.stdout, "deleted acme/lib 1.0.0 sha256-") {
		t.Fatalf("--force: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if r := runApp(t, []string{"store", "status"}, inDir(dir), storeDir); !strings.Contains(r.stdout, "packages: 0\n") {
		t.Errorf("after delete:\n%s", r.stdout)
	}
}

// Reading a read-only store works; changing it fails with a card and changes nothing.
func TestStoreReadOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to read-only directories")
	}
	dir, _ := offlineProject(t)
	base := filepath.Join(t.TempDir(), "store")
	storeDir := withEnv("PICO_STORE_DIR", base)
	if r := runApp(t, []string{"install", "--no-scripts", "--no-dev"}, inDir(dir), storeDir); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	readOnly(t, base)
	for _, action := range []string{"status", "verify"} {
		if r := runApp(t, []string{"store", action}, inDir(dir), storeDir); r.code != 0 {
			t.Errorf("%s: code %d\n%s", action, r.code, r.stderr)
		}
	}
	r := runApp(t, []string{"store", "prune", "--keep=0s"}, inDir(dir), storeDir)
	if r.code != 1 || !strings.Contains(r.stderr, "is read-only, nothing was changed") {
		t.Fatalf("prune: code %d\n%s", r.code, r.stderr)
	}
	if r := runApp(t, []string{"store", "status"}, inDir(dir), storeDir); !strings.Contains(r.stdout, "packages: 1\n") {
		t.Errorf("after a refused prune:\n%s", r.stdout)
	}
}

// readOnly takes write permission from everything under dir until the test ends.
func readOnly(t *testing.T, dir string) {
	t.Helper()
	chmod := func(mode func(os.FileMode) os.FileMode) error {
		return filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			return os.Chmod(p, mode(info.Mode().Perm())) // #nosec G122 -- the test's own temp dir.
		})
	}
	t.Cleanup(func() { _ = chmod(func(m os.FileMode) os.FileMode { return m | 0o200 }) })
	if err := chmod(func(m os.FileMode) os.FileMode { return m &^ 0o222 }); err != nil {
		t.Fatal(err)
	}
}

// Export writes beside the target and renames it into place: a failed export leaves an existing file as it
// was, a successful one replaces it with the file's permissions, no temporary file is left either way, and
// a file the user may not write stays refused.
func TestStoreExportReplacesTheFileOnlyWhenItSucceeds(t *testing.T) {
	dir, _ := offlineProject(t)
	storeDir := filepath.Join(t.TempDir(), "store")
	env := withEnv("PICO_STORE_DIR", storeDir)
	if r := runApp(t, []string{"install", "--no-scripts", "--no-dev"}, inDir(dir), env); r.code != 0 {
		t.Fatalf("install: code %d\n%s", r.code, r.stderr)
	}
	out := t.TempDir()
	target := filepath.Join(out, "store.tar")
	if err := os.WriteFile(target, []byte("earlier export"), 0o640); err != nil {
		t.Fatal(err)
	}
	// A stored file that went missing makes the export fail halfway.
	files, err := filepath.Glob(filepath.Join(storeDir, "*", "files", "*", "*"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no stored files under %s (%v)", storeDir, err)
	}
	stored, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(files[0]); err != nil {
		t.Fatal(err)
	}
	if r := runApp(t, []string{"store", "export", target}, inDir(dir), env); r.code == 0 {
		t.Fatal("the export succeeded without a stored file")
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "earlier export" {
		t.Fatalf("the failed export changed the file: %q (%v)", data, err)
	}
	if err := os.WriteFile(files[0], stored, 0o444); err != nil { // #nosec G703 -- a file in the test's own store.
		t.Fatal(err)
	}
	if r := runApp(t, []string{"store", "export", target}, inDir(dir), env); r.code != 0 {
		t.Fatalf("export: code %d\n%s", r.code, r.stderr)
	}
	if data, err := os.ReadFile(target); err != nil || !strings.HasPrefix(string(data), "pico-store-export") {
		t.Fatalf("the export did not replace the file (%v)", err)
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("the replaced file's mode is %v (%v), want 0640", info.Mode().Perm(), err)
	}
	if entries, _ := os.ReadDir(out); len(entries) != 1 {
		t.Errorf("left %d files beside the export, want only store.tar", len(entries))
	}
	// A file the user may not write stays refused, although the folder would take the renamed export.
	readOnly := filepath.Join(out, "read-only.tar")
	if err := os.WriteFile(readOnly, []byte("kept"), 0o444); err != nil {
		t.Fatal(err)
	}
	if r := runApp(t, []string{"store", "export", readOnly}, inDir(dir), env); r.code == 0 {
		t.Error("the export replaced a read-only file")
	}
	if data, _ := os.ReadFile(readOnly); string(data) != "kept" {
		t.Errorf("the read-only file changed to %d bytes", len(data))
	}
}
