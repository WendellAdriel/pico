package store

import (
	"os"
	"path/filepath"
	"testing"
)

// A project on the store's filesystem gets clones or links, and the probe leaves nothing behind.
func TestAutoSharesOnTheStoresFilesystem(t *testing.T) {
	s := openStore(t)
	dir := filepath.Join(s.base, "project")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if mode := s.Auto(dir); mode != Clone && mode != Hardlink {
		t.Fatalf("Auto picked %q", mode)
	}
	for _, d := range []string{dir, filepath.Join(s.Root(), "tmp")} {
		if left, _ := os.ReadDir(d); len(left) != 0 {
			t.Fatalf("%s holds %d probe files", d, len(left))
		}
	}
}

// Without a directory to probe, Auto keeps files private.
func TestAutoCopiesWhenItCannotProbe(t *testing.T) {
	s := openStore(t)
	if mode := s.Auto(filepath.Join(s.base, "missing")); mode != CloneOrCopy() {
		t.Fatalf("Auto picked %q", mode)
	}
}
