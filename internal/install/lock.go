package install

import (
	"context"
	"os"
	"path/filepath"

	"github.com/WendellAdriel/pico/internal/store"
)

// HeldLockEnv names the project lock a Pico holds while its scripts run. A Pico those scripts start uses
// that lock instead of waiting for it, as a nested Composer would not wait either.
const HeldLockEnv = "PICO_HELD_PROJECT_LOCK"

// PicoDir is vendor/.pico, Pico's machine-local state for the project (decision 0002).
const PicoDir = ".pico"

// ProjectLockPath is the lock file LockProject takes for vendorDir.
func ProjectLockPath(vendorDir string) string {
	return filepath.Join(vendorDir, PicoDir, "project.lock")
}

// LockProject holds the project for a whole install: the operations, installed.json and the lock files.
// A second Pico run on the same vendor directory waits for the first. The lock file lives in vendor/.pico.
func LockProject(ctx context.Context, vendorDir string) (store.Unlock, error) {
	path := ProjectLockPath(vendorDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return nil, err
	}
	if heldByParent(path) || heldByCaller(ctx, path) {
		return func() error { return nil }, nil
	}
	return store.LockExclusive(ctx, path)
}

type heldLockKey struct{}

// WithHeldLock marks the project lock at path as held by the run that starts a nested install in this
// process, so the nested install does not wait on it.
func WithHeldLock(ctx context.Context, path string) context.Context {
	if path == "" {
		return ctx
	}
	return context.WithValue(ctx, heldLockKey{}, path)
}

func heldByCaller(ctx context.Context, path string) bool {
	held, _ := ctx.Value(heldLockKey{}).(string)
	if held == "" {
		return false
	}
	a, errA := os.Stat(held)
	b, errB := os.Stat(path)
	return errA == nil && errB == nil && os.SameFile(a, b)
}

func heldByParent(path string) bool {
	held := os.Getenv(HeldLockEnv)
	if held == "" {
		return false
	}
	a, errA := os.Stat(held) // #nosec G703 -- the path is only compared with the project's own lock file.
	b, errB := os.Stat(path)
	return errA == nil && errB == nil && os.SameFile(a, b)
}
