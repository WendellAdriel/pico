package store

import (
	"errors"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"unsafe"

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
	if err := sealFile(f, sum); err != nil {
		return err
	}
	return unix.Linkat(unix.AT_FDCWD, proc, unix.AT_FDCWD, target, unix.AT_SYMLINK_FOLLOW)
}

// sealFile is seal on an open file: utimensat with no path sets the times of the file itself, as futimens
// does, without resolving a /proc path.
func sealFile(f *os.File, sum string) error {
	at := unix.NsecToTimespec(sealTime(sum).UnixNano())
	ts := [2]unix.Timespec{at, at}
	_, _, errno := unix.Syscall6(unix.SYS_UTIMENSAT, f.Fd(), 0, uintptr(unsafe.Pointer(&ts[0])), 0, 0, 0) // #nosec G103 -- utimensat reads ts during the call.
	if errno != 0 {
		return &os.PathError{Op: "utimensat", Path: f.Name(), Err: errno}
	}
	return nil
}
