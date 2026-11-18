package install

import (
	"context"
	"os"
	"path/filepath"

	"github.com/WendellAdriel/pico/internal/store"
)

// LockProject holds the project for a whole install: the operations, installed.json and the lock files.
// A second Pico run on the same vendor directory waits for the first. The lock file lives in vendor/.pico.
func LockProject(ctx context.Context, vendorDir string) (store.Unlock, error) {
	dir := filepath.Join(vendorDir, ".pico")
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return nil, err
	}
	return store.LockExclusive(ctx, filepath.Join(dir, "project.lock"))
}
