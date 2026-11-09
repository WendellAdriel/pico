package store

import (
	"errors"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

// cloneFile uses clonefile(2), which APFS supports. The clone keeps the source's mode, so perm is applied after.
func cloneFile(src, dst string, perm fs.FileMode) error {
	if err := unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EXDEV) {
			return ErrCloneUnsupported
		}
		return err
	}
	return os.Chmod(dst, perm)
}
