//go:build !windows

package fsutil

import "golang.org/x/sys/unix"

// FreeSpace is disk_free_space: the bytes available to an unprivileged user on the disk holding path.
func FreeSpace(path string) (uint64, bool) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return 0, false
	}
	return uint64(stat.Bavail) * uint64(stat.Bsize), true //nolint:gosec,unconvert // The field types differ by OS.
}
