// Package store puts package files from the shared store into projects: a clone where the filesystem can
// make one, otherwise a hardlink (decision 0013), or private copies on request (decision 0005).
package store

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

type Mode string

const (
	Copy Mode = "copy"
	// KernelCopy lets the OS copy the bytes. On Linux that is copy_file_range, which btrfs and XFS turn
	// into a clone; elsewhere it is the same as Copy.
	KernelCopy Mode = "kernel copy"
	Clone      Mode = "clone"
	// Hardlink shares the store's file with the project instead of making a private one, so a change made
	// through the project reaches the store and every project that links the file (decision 0013).
	// CheckLinkable finds and repairs such a change before a file is linked again.
	Hardlink Mode = "hardlink"
)

// ErrCloneUnsupported means the filesystem cannot clone this file, so a clone mode would have to fall back.
var ErrCloneUnsupported = errors.New("filesystem cannot clone files")

// MaterializeTree recreates the tree at src under dst. Directories are always new and private to the project;
// only regular files are copied or cloned.
func MaterializeTree(src, dst string, mode Mode) error {
	return filepath.WalkDir(src, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := entry.Info()
		if err != nil {
			return err
		}
		switch {
		case entry.IsDir():
			return os.MkdirAll(target, 0o755)
		case entry.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target) // #nosec G122 -- recreates a link found in Pico's own store; the link is copied, not followed.
		case !entry.Type().IsRegular():
			return fmt.Errorf("%s: unsupported file type %v", path, entry.Type())
		}
		// A private file is always owner-writable, as Composer leaves it, even when the store copy is read-only.
		return materializeFile(path, target, info.Mode().Perm()|0o200, mode)
	})
}

func copyFile(src, dst string, perm fs.FileMode, kernel bool) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	var reader io.Reader = in
	if !kernel {
		// Hiding the *os.File keeps io.Copy off copy_file_range, so the bytes pass through Pico.
		reader = struct{ io.Reader }{in}
	}
	if _, err := io.Copy(out, reader); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func materializeFile(src, dst string, perm fs.FileMode, mode Mode) error {
	switch mode {
	case Copy:
		return copyFile(src, dst, perm, false)
	case KernelCopy:
		return copyFile(src, dst, perm, true)
	case Clone:
		return cloneFile(src, dst, perm)
	case Hardlink:
		return linkFile(src, dst, perm)
	}
	return fmt.Errorf("unknown mode %q", mode)
}
