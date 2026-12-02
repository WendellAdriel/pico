package install

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/binary"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/ui"
)

func pathPackageJSON(name, version, dir string, bins ...string) json.RawMessage {
	binList, _ := json.Marshal(bins)
	if bins == nil {
		binList = []byte("[]")
	}
	return json.RawMessage(`{"name": "` + name + `", "version": "` + version + `", "dist": {"type": "path", "url": "../packages/` + dir + `", "reference": "` + version + `"},
		"bin": ` + string(binList) + `, "transport-options": {"symlink": false}}`)
}

func newManager(project string, errOut *bytes.Buffer) *Manager {
	io := &ui.IO{Err: errOut, Verbosity: ui.Normal}
	vendor := filepath.Join(project, "vendor")
	return &Manager{IO: io, VendorDir: vendor, Cwd: project, Getenv: func(string) (string, bool) { return "", false },
		Binaries: &binary.Installer{IO: io, BinDir: filepath.Join(vendor, "bin"), BinCompat: "auto", VendorDir: vendor}}
}

func installedNames(t *testing.T, project string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(project, "vendor", "composer", "installed.json"))
	if err != nil {
		t.Fatal(err)
	}
	var installed struct {
		Packages []struct{ Name, Version string } `json:"packages"`
	}
	if err := json.Unmarshal(data, &installed); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range installed.Packages {
		names = append(names, p.Name+"@"+p.Version)
	}
	return strings.Join(names, " ")
}

// An operation that fails after its files were swapped in gets the previous package back, while the
// operations before it stay recorded in installed.json.
func TestFailedOperationRestoresThePreviousPackage(t *testing.T) {
	project := managerFixture(t)
	t.Chdir(project)
	var errOut bytes.Buffer
	first := []step{
		{Op: "install", Package: pathPackageJSON("acme/linked", "1.0.0", "linked")},
		{Op: "install", Package: pathPackageJSON("acme/copied", "1.0.0", "copied")},
	}
	local := localRepository(t, filepath.Join(project, "vendor"))
	if err := newManager(project, &errOut).Execute(local, operations(t, local, first), true); err != nil {
		t.Fatal(err)
	}
	before := tree(t, filepath.Join(project, "vendor", "acme", "copied"))

	// A file where vendor/bin belongs makes the binary step fail after the files were moved aside.
	if err := os.WriteFile(filepath.Join(project, "vendor", "bin"), []byte("in the way"), 0o644); err != nil {
		t.Fatal(err)
	}
	second := []step{
		{Op: "install", Package: json.RawMessage(`{"name": "acme/meta", "version": "1.0.0", "type": "metapackage"}`)},
		{Op: "uninstall", Initial: "acme/copied"},
	}
	errOut.Reset()
	local = localRepository(t, filepath.Join(project, "vendor"))
	err := newManager(project, &errOut).Execute(local, operations(t, local, second), true)
	if err == nil {
		t.Fatal("the uninstall succeeded with vendor/bin blocked")
	}
	if want := "  - Installing acme/meta (1.0.0)\n  - Removing acme/copied (1.0.0)\n    Uninstall of acme/copied failed\n"; errOut.String() != want {
		t.Errorf("output %q, want %q", errOut.String(), want)
	}
	compareTrees(t, "restored package", tree(t, filepath.Join(project, "vendor", "acme", "copied")), before)
	if got := installedNames(t, project); got != "acme/copied@1.0.0 acme/linked@1.0.0 acme/meta@1.0.0" {
		t.Errorf("installed.json lists %q", got)
	}
	if _, err := os.Stat(filepath.Join(project, "vendor", "composer", ".pico-tx")); !os.IsNotExist(err) {
		t.Errorf("the transaction area is still there: %v", err)
	}
}

// A run that died between moving a package aside and recording the operation is repaired by the next run.
func TestNextRunRepairsAnInterruptedOperation(t *testing.T) {
	project := managerFixture(t)
	t.Chdir(project)
	var errOut bytes.Buffer
	local := localRepository(t, filepath.Join(project, "vendor"))
	install := []step{{Op: "install", Package: pathPackageJSON("acme/linked", "1.0.0", "linked")}}
	if err := newManager(project, &errOut).Execute(local, operations(t, local, install), true); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(project, "vendor", "acme", "linked")
	before := tree(t, target)

	// Simulate the crash: the package is aside, a half-filled stage is left, and the journal says so.
	tx := filepath.Join(project, "vendor", "composer", ".pico-tx")
	aside := filepath.Join(tx, "old-1")
	if err := os.MkdirAll(filepath.Join(tx, "stage-2", "half"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(target, aside); err != nil {
		t.Fatal(err)
	}
	installed, err := os.ReadFile(filepath.Join(project, "vendor", "composer", "installed.json"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(installed)
	journal, _ := json.Marshal(journal{Installed: hex.EncodeToString(sum[:]), Moves: []move{{Target: target, Aside: aside}}})
	if err := os.WriteFile(filepath.Join(tx, "journal.json"), journal, 0o644); err != nil {
		t.Fatal(err)
	}

	local = localRepository(t, filepath.Join(project, "vendor"))
	if err := newManager(project, &errOut).Execute(local, nil, true); err != nil {
		t.Fatal(err)
	}
	compareTrees(t, "repaired package", tree(t, target), before)
	if _, err := os.Stat(tx); !os.IsNotExist(err) {
		t.Errorf("the transaction area is still there: %v", err)
	}
}

// interruptedWrite records installed.json and then fails, as a run that dies right after the write.
type interruptedWrite struct {
	*repository.InstalledFilesystem
}

func (w interruptedWrite) Write(devMode bool, paths repository.InstallPaths, cwd string) error {
	if err := w.InstalledFilesystem.Write(devMode, paths, cwd); err != nil {
		return err
	}
	return errors.New("interrupted after the write")
}

// An operation installed.json already records is kept, not rolled back.
func TestRecordedOperationIsKept(t *testing.T) {
	project := managerFixture(t)
	t.Chdir(project)
	var errOut bytes.Buffer
	local := localRepository(t, filepath.Join(project, "vendor"))
	install := []step{{Op: "install", Package: pathPackageJSON("acme/copied", "1.0.0", "copied")}}
	if err := newManager(project, &errOut).Execute(local, operations(t, local, install), true); err != nil {
		t.Fatal(err)
	}

	local = localRepository(t, filepath.Join(project, "vendor"))
	uninstall := []step{{Op: "uninstall", Initial: "acme/copied"}}
	err := newManager(project, &errOut).Execute(interruptedWrite{local}, operations(t, local, uninstall), true)
	if err == nil || err.Error() != "interrupted after the write" {
		t.Fatalf("error %v", err)
	}
	if got := installedNames(t, project); got != "" {
		t.Errorf("installed.json lists %q", got)
	}
	if _, err := os.Stat(filepath.Join(project, "vendor", "acme", "copied")); !os.IsNotExist(err) {
		t.Errorf("the removed package came back: %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, "vendor", "composer", ".pico-tx")); !os.IsNotExist(err) {
		t.Errorf("the transaction area is still there: %v", err)
	}
}

// failedWrite fails before installed.json changes.
type failedWrite struct {
	*repository.InstalledFilesystem
}

func (failedWrite) Write(bool, repository.InstallPaths, string) error {
	return errors.New("cannot write installed.json")
}

// An uninstall whose write fails gets the package back, even after its empty vendor folder was removed.
func TestFailedWriteRestoresTheVendorFolder(t *testing.T) {
	project := managerFixture(t)
	t.Chdir(project)
	var errOut bytes.Buffer
	local := localRepository(t, filepath.Join(project, "vendor"))
	install := []step{{Op: "install", Package: pathPackageJSON("acme/copied", "1.0.0", "copied")}}
	if err := newManager(project, &errOut).Execute(local, operations(t, local, install), true); err != nil {
		t.Fatal(err)
	}
	before := tree(t, filepath.Join(project, "vendor", "acme", "copied"))

	local = localRepository(t, filepath.Join(project, "vendor"))
	uninstall := []step{{Op: "uninstall", Initial: "acme/copied"}}
	err := newManager(project, &errOut).Execute(failedWrite{local}, operations(t, local, uninstall), true)
	if err == nil || err.Error() != "cannot write installed.json" {
		t.Fatalf("error %v", err)
	}
	compareTrees(t, "restored package", tree(t, filepath.Join(project, "vendor", "acme", "copied")), before)
}

// A download failure stops the run before vendor changes.
func TestDownloadFailureChangesNothing(t *testing.T) {
	project := managerFixture(t)
	t.Chdir(project)
	var errOut bytes.Buffer
	local := localRepository(t, filepath.Join(project, "vendor"))
	ops := []step{
		{Op: "install", Package: pathPackageJSON("acme/linked", "1.0.0", "linked")},
		{Op: "install", Package: pathPackageJSON("acme/gone", "1.0.0", "gone")},
	}
	err := newManager(project, &errOut).Execute(local, operations(t, local, ops), true)
	if err == nil || !strings.Contains(err.Error(), `Source path "../packages/gone" is not found for package acme/gone`) {
		t.Fatalf("error %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, "vendor", "acme")); !os.IsNotExist(err) {
		t.Fatalf("vendor changed: %v", err)
	}
}

// On a color terminal a failed operation shows one card that names the package and the reason, not a
// card with only a title before the error's own.
func TestFailedOperationDrawsOneCard(t *testing.T) {
	project := managerFixture(t)
	t.Chdir(project)
	var errOut bytes.Buffer
	local := localRepository(t, filepath.Join(project, "vendor"))
	if err := newManager(project, &errOut).Execute(local, operations(t, local, []step{{Op: "install", Package: pathPackageJSON("acme/copied", "1.0.0", "copied")}}), true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "vendor", "bin"), []byte("in the way"), 0o644); err != nil {
		t.Fatal(err)
	}
	errOut.Reset()
	manager := newManager(project, &errOut)
	manager.IO.ErrDecorated = true
	local = localRepository(t, filepath.Join(project, "vendor"))
	err := manager.Execute(local, operations(t, local, []step{{Op: "uninstall", Initial: "acme/copied"}}), true)
	var carded ui.Carded
	if !errors.As(err, &carded) || carded.Card().Title != "Uninstall of acme/copied failed" || len(carded.Card().Body) != 1 {
		t.Fatalf("error %v must carry the failed operation's card", err)
	}
	if strings.Contains(errOut.String(), "failed") {
		t.Errorf("no separate card before the error:\n%s", errOut.String())
	}
}
