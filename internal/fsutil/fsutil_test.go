package fsutil

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSafeFilePutContentsCreatesTheFileWithTheGivenMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := SafeFilePutContents(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	assertFile(t, path, "{}\n", 0o600)
	assertNoTempFiles(t, filepath.Dir(path))
}

func TestSafeFilePutContentsKeepsTheModeOfAReplacedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SafeFilePutContents(path, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	assertFile(t, path, "new", 0o600)
	assertNoTempFiles(t, filepath.Dir(path))
}

func TestSafeFilePutContentsWritesThroughASymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.json")
	link := filepath.Join(dir, "composer.json")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil { // #nosec G306 -- a test fixture.
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if err := SafeFilePutContents(link, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("the link was replaced: %v", err)
	}
	assertFile(t, target, "new", 0o644)
	assertNoTempFiles(t, dir)
}

func TestSafeFilePutContentsWritesInPlaceInAReadOnlyDirectory(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs Unix directory permissions and a non-root user")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil { // #nosec G302 -- a read-only test directory.
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) // #nosec G302 -- restores the test directory.
	if err := SafeFilePutContents(path, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	assertFile(t, path, "new", 0o600)
	assertNoTempFiles(t, dir)
}

func TestRealpathResolvesSymlinksAboveARelativePath(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	link := filepath.Join(dir, "link")
	if err := os.Mkdir(real, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "composer.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	t.Chdir(link)
	want, err := filepath.EvalSymlinks(filepath.Join(real, "composer.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := Realpath("./composer.json"); !ok || got != want {
		t.Errorf("Realpath = %q, %v, want %q", got, ok, want)
	}
	if _, ok := Realpath("missing.json"); ok {
		t.Error("a missing path resolved")
	}
}

func assertFile(t *testing.T, path, content string, perm fs.FileMode) {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- a test file.
	if err != nil || string(data) != content {
		t.Fatalf("content %q (%v), want %q", data, err, content)
	}
	if runtime.GOOS == "windows" {
		return
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != perm {
		t.Errorf("mode %v (%v), want %v", info.Mode().Perm(), err, perm)
	}
}

func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "*.tmp"))
	if err != nil || len(matches) > 0 {
		t.Errorf("temporary files left: %v (%v)", matches, err)
	}
}
