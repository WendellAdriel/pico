package store

import (
	"errors"
	"os"
	"strconv"
	"sync"
	"sync/atomic"

	"golang.org/x/sys/unix"
)

// noAnonymous is set once O_TMPFILE or /proc/self/fd turns out to be missing, so later blobs skip the try.
var (
	noAnonymous atomic.Bool
	procChecked sync.Once
)

// openAnonymous opens an unnamed file in dir (O_TMPFILE), which saves the temporary name and the rename
// that would replace it.
func openAnonymous(dir string) (*os.File, error) {
	procChecked.Do(func() {
		if _, err := os.Stat("/proc/self/fd"); err != nil {
			noAnonymous.Store(true)
		}
	})
	if noAnonymous.Load() {
		return nil, errNoAnonymous
	}
	f, err := os.OpenFile(dir, os.O_RDWR|unix.O_TMPFILE, 0o644) // #nosec G304 -- the store's own tmp directory.
	if err == nil {
		return f, nil
	}
	if errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EISDIR) || errors.Is(err, unix.EINVAL) {
		noAnonymous.Store(true)
		return nil, errNoAnonymous
	}
	return nil, err
}

// linkAnonymous seals f and gives it the name target. Linking through /proc needs no capability, unlike
// AT_EMPTY_PATH.
func linkAnonymous(f *os.File, sum, target string) error {
	proc := "/proc/self/fd/" + strconv.Itoa(int(f.Fd()))
	if err := seal(proc, sum); err != nil {
		return err
	}
	return unix.Linkat(unix.AT_FDCWD, proc, unix.AT_FDCWD, target, unix.AT_SYMLINK_FOLLOW)
}
