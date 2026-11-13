package install

import (
	"os"
	"path/filepath"
	"testing"
)

// A rollback that cannot put a package back keeps the journal and the package moved aside.
func TestFailedRollbackKeepsTheJournal(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	composerDir := filepath.Join(t.TempDir(), "vendor", "composer")
	target := filepath.Join(filepath.Dir(composerDir), "acme", "pkg")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	tx, err := openTransaction(composerDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.discard(target); err != nil {
		t.Fatal(err)
	}
	// A new directory the rollback cannot delete takes the package's place.
	locked := filepath.Join(target, "locked")
	if err := os.MkdirAll(filepath.Join(locked, "file"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	if err := tx.close(); err == nil {
		t.Fatal("close reported no error")
	}
	if _, err := os.Stat(tx.journal()); err != nil {
		t.Errorf("the journal is gone: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tx.dir, "old-1")); err != nil {
		t.Errorf("the original package is gone: %v", err)
	}
}
