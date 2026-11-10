//go:build windows

package fsutil

import (
	"io/fs"
	"os"
)

// keepOwner has nothing to keep on Windows, where PHP's stat reports no owner either.
func keepOwner(*os.File, fs.FileInfo) bool {
	return true
}

// IsWritable reports whether path is writable, as PHP's is_writable does on Windows: a file is writable
// unless it is read-only.
func IsWritable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().Perm()&0o200 != 0
}
