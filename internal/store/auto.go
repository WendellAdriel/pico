package store

import (
	"os"
	"path/filepath"
)

// Auto picks the default mode for projects under dir (decision 0013): a clone where the store's
// filesystem can clone into dir, otherwise a hardlink, otherwise CloneOrCopy. It tries both on one small
// file, so a filesystem that can do neither isn't tried for every file.
func (s *Store) Auto(dir string) Mode {
	src, err := os.CreateTemp(filepath.Join(s.root, "tmp"), "probe-")
	if err != nil {
		return CloneOrCopy()
	}
	_, err = src.WriteString("pico")
	if closeErr := src.Close(); err == nil {
		err = closeErr
	}
	defer func() { _ = os.Remove(src.Name()) }()
	if err != nil {
		return CloneOrCopy()
	}
	dst, err := os.CreateTemp(dir, ".pico-probe-")
	if err != nil {
		return CloneOrCopy()
	}
	target := dst.Name()
	_ = dst.Close()
	_ = os.Remove(target)
	defer func() { _ = os.Remove(target) }()
	if cloneFile(src.Name(), target, 0o644) == nil {
		return Clone
	}
	_ = os.Remove(target)
	if os.Link(src.Name(), target) == nil {
		return Hardlink
	}
	return CloneOrCopy()
}
