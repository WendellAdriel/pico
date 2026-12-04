package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// lockRetry is how often a waiting process tries a held lock again. The OS calls block without a way to
// cancel them, so Pico polls to honor the context.
const lockRetry = 20 * time.Millisecond

// Unlock releases a lock.
type Unlock func() error

// Shared takes the store-wide lock that installs hold while they read and add content. Any number of
// processes can hold it together.
func (s *Store) Shared(ctx context.Context) (Unlock, error) {
	return lockFile(ctx, filepath.Join(s.root, "store.lock"), false)
}

// Exclusive takes the store-wide lock prune and repair need, after every installer has let go.
func (s *Store) Exclusive(ctx context.Context) (Unlock, error) {
	return lockFile(ctx, filepath.Join(s.root, "store.lock"), true)
}

// LockKey serializes work on one package download, so concurrent installs download and extract it once.
func (s *Store) LockKey(ctx context.Context, key string) (Unlock, error) {
	return lockFile(ctx, filepath.Join(s.root, "locks", hashName(key)+".lock"), true)
}

func lockFile(ctx context.Context, path string, exclusive bool) (Unlock, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil && !exclusive && errors.Is(err, fs.ErrNotExist) {
		// The store does not exist yet, so nothing can hold its lock.
		return func() error { return nil }, nil
	}
	if err != nil && !exclusive && (errors.Is(err, fs.ErrPermission) || errors.Is(err, unix.EROFS)) {
		// A read-only store still takes the shared lock through a read-only descriptor, which flock accepts.
		f, err = os.Open(path) // #nosec G304 -- the store's own lock file.
		if errors.Is(err, fs.ErrNotExist) {
			// No process ever wrote this store, so none can hold the lock.
			return func() error { return nil }, nil
		}
	}
	if err != nil {
		return nil, err
	}
	for {
		locked, err := tryLock(f, exclusive)
		if err != nil {
			_ = f.Close()
			return nil, err
		}
		if locked {
			return func() error {
				unlockErr := unlock(f)
				closeErr := f.Close()
				if unlockErr != nil {
					return unlockErr
				}
				return closeErr
			}, nil
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(lockRetry):
		}
	}
}

// LockExclusive takes an exclusive lock on the file at path, creating it, and waits until the lock is
// free or ctx ends. Projects use it to keep two runs from changing vendor at the same time.
func LockExclusive(ctx context.Context, path string) (Unlock, error) {
	return lockFile(ctx, path, true)
}

// tryLock uses flock, which Linux and macOS both have. The OS drops the lock when the process dies.
func tryLock(f *os.File, exclusive bool) (bool, error) {
	how := unix.LOCK_SH
	if exclusive {
		how = unix.LOCK_EX
	}
	err := unix.Flock(int(f.Fd()), how|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}

func unlock(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_UN)
}
