package fsutil

import (
	"io/fs"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// keepOwner gives the temporary file the target's owner and group, or reports that it cannot.
func keepOwner(handle *os.File, target fs.FileInfo) bool {
	want, ok := target.Sys().(*syscall.Stat_t)
	if !ok {
		return true
	}
	info, err := handle.Stat()
	if err != nil {
		return false
	}
	have, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	if have.Uid == want.Uid && have.Gid == want.Gid {
		return true
	}
	return handle.Chown(int(want.Uid), int(want.Gid)) == nil
}

// IsWritable reports whether the current user may write path, as PHP's is_writable does.
func IsWritable(path string) bool {
	return unix.Access(path, unix.W_OK) == nil
}

// IsExecutable reports whether the current user may execute path, as PHP's is_executable does.
func IsExecutable(path string) bool {
	return unix.Access(path, unix.X_OK) == nil
}
