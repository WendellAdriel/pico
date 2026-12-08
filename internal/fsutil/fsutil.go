// Package fsutil holds file operations that follow Composer's Filesystem helpers.
package fsutil

import (
	"crypto/rand"
	"encoding/hex"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// SafeFilePutContents replaces path atomically, as Filesystem::safeFilePutContents does: it writes a
// private temporary file next to the target, keeps the target's owner, group and mode, and renames it into
// place. Symlinks are written through. A new file gets newPerm. When the atomic route is not possible, the
// file is written in place.
func SafeFilePutContents(path string, content []byte, newPerm fs.FileMode) error {
	if replaceFile(path, content, newPerm) {
		return nil
	}
	return os.WriteFile(path, content, newPerm) // #nosec G306 -- the caller picks the mode, 0600 for credentials.
}

func replaceFile(path string, content []byte, newPerm fs.FileMode) bool {
	if info, err := os.Lstat(path); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return false
		}
		path = resolved
	}
	target, statErr := os.Stat(path)
	if statErr == nil && !IsWritable(path) {
		return false
	}
	suffix := make([]byte, 5)
	if _, err := rand.Read(suffix); err != nil {
		return false
	}
	tempPath := path + "~" + hex.EncodeToString(suffix) + ".tmp"
	// A replacement starts private and takes the target's mode at the end; a new file starts with newPerm,
	// which the umask narrows as it does for PHP's 0666 & ~umask().
	createPerm := fs.FileMode(0o600)
	if statErr != nil {
		createPerm = newPerm
	}
	handle, err := os.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, createPerm) // #nosec G304 -- next to the target.
	if err != nil {
		return false
	}
	written := statErr != nil || keepOwner(handle, target)
	if written {
		n, err := handle.Write(content)
		written = err == nil && n == len(content)
	}
	written = handle.Close() == nil && written
	if written {
		if statErr == nil {
			_ = os.Chmod(tempPath, target.Mode().Perm())
		}
		if os.Rename(tempPath, path) == nil {
			return true
		}
	}
	_ = os.Remove(tempPath)
	return false
}

// IsReadable reports whether the file can be opened for reading.
func IsReadable(path string) bool {
	f, err := os.Open(path) // #nosec G304 -- the caller names the file.
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

// IsFile reports whether path is a regular file, following symlinks, as PHP's is_file does.
func IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// Exists reports whether path exists, as PHP's file_exists does: a path it cannot stat does not exist.
func Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// IsDir reports whether path is a directory, following symlinks, as PHP's is_dir does.
func IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// Realpath is PHP's realpath: the absolute path with symlinks resolved, or false when path is missing.
func Realpath(path string) (string, bool) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", false
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	return resolved, err == nil
}

// FilePutContentsIfModified is Filesystem::filePutContentsIfModified: it replaces the file only when its
// content differs.
func FilePutContentsIfModified(path string, content []byte) error {
	current, err := os.ReadFile(path) // #nosec G304 -- files Pico generates.
	if err == nil && string(current) == string(content) {
		return nil
	}
	return SafeFilePutContents(path, content, 0o666)
}

// IsLink reports whether path is a symbolic link, as PHP's is_link does.
func IsLink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&fs.ModeSymlink != 0
}

// HashFile returns the hex digest of the file's content under h, as PHP's hash_file does.
func HashFile(path string, h hash.Hash) (string, error) {
	f, err := os.Open(path) // #nosec G304 -- the caller names the file.
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
