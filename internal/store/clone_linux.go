package store

import (
	"errors"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

// cloneFile uses the FICLONE ioctl, which btrfs, XFS (reflink=1) and bcachefs support and ext4 does not.
func cloneFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	cloneErr := unix.IoctlFileClone(int(out.Fd()), int(in.Fd()))
	closeErr := out.Close()
	if cloneErr != nil {
		_ = os.Remove(dst)
		if errors.Is(cloneErr, unix.EOPNOTSUPP) || errors.Is(cloneErr, unix.EXDEV) || errors.Is(cloneErr, unix.EINVAL) || errors.Is(cloneErr, unix.ENOTTY) {
			return ErrCloneUnsupported
		}
		return cloneErr
	}
	return closeErr
}
