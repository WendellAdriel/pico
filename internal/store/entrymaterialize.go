package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/WendellAdriel/pico/internal/fsutil"
)

// CloneOrCopy is the private-files mode for this OS (decision 0005): copy_file_range on Linux, which
// clones on btrfs and XFS; clonefile on macOS; a copy on Windows.
func CloneOrCopy() Mode {
	switch runtime.GOOS {
	case "linux":
		return KernelCopy
	case "darwin":
		return Clone
	}
	return Copy
}

// Report says what a materialization did, including how many clones fell back to a copy.
type Report struct {
	Files     int
	Links     int
	Fallbacks int
}

// Materialize creates dst, which must not exist, with private copies or clones of the entry's files.
// Directories come first and symlinks last, so no file is written through a link.
func (s *Store) Materialize(entry *Entry, dst string, mode Mode, workers int) (Report, error) {
	if workers < 1 {
		return Report{}, fmt.Errorf("workers must be at least 1, got %d", workers)
	}
	if err := entry.validate(); err != nil {
		return Report{}, err
	}
	if err := makeDirs(entry, dst); err != nil {
		return Report{}, err
	}
	var files []File
	var report Report
	for _, f := range entry.Files {
		if f.Link == "" {
			files = append(files, f)
		}
	}
	report.Files = len(files)
	var fallbacks atomic.Int64
	err := parallel(len(files), workers, func(i int) error {
		fellBack, err := s.materializeOne(files[i], dst, mode)
		if fellBack {
			fallbacks.Add(1)
		}
		return err
	})
	report.Fallbacks = int(fallbacks.Load())
	if err != nil {
		return report, err
	}
	for _, l := range entry.Files {
		if l.Link == "" {
			continue
		}
		if err := os.Symlink(filepath.FromSlash(l.Link), filepath.Join(dst, filepath.FromSlash(l.Path))); err != nil {
			return report, err
		}
		report.Links++
	}
	return report, nil
}

// makeDirs creates dst and every directory the entry's files need, parents first.
func makeDirs(entry *Entry, dst string) error {
	if err := os.Mkdir(dst, 0o755); err != nil {
		return err
	}
	seen := map[string]bool{".": true}
	var dirs []string
	add := func(dir string) {
		for ; !seen[dir]; dir = path.Dir(dir) {
			seen[dir] = true
			dirs = append(dirs, dir)
		}
	}
	for _, d := range entry.Dirs {
		add(path.Clean(d))
	}
	for _, f := range entry.Files {
		add(path.Dir(f.Path))
	}
	// A parent sorts before its children, so each Mkdir finds its parent made.
	slices.Sort(dirs)
	for _, d := range dirs {
		if err := os.Mkdir(filepath.Join(dst, filepath.FromSlash(d)), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	return nil
}

// parallel runs work for each index on up to workers goroutines and joins the errors.
func parallel(n, workers int, work func(i int) error) error {
	var next atomic.Int64
	var mu sync.Mutex
	var errs []error
	var wg sync.WaitGroup
	for range min(workers, n) {
		wg.Go(func() {
			for i := int(next.Add(1)) - 1; i < n; i = int(next.Add(1)) - 1 {
				if err := work(i); err != nil {
					mu.Lock()
					errs = append(errs, err)
					mu.Unlock()
				}
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

// materializeOne writes one private file. A clone the filesystem cannot make falls back to a copy.
func (s *Store) materializeOne(f File, dst string, mode Mode) (bool, error) {
	perm := fs.FileMode(0o644)
	if f.Exec {
		perm = 0o755
	}
	source := s.filePath(f.SHA256)
	target := filepath.Join(dst, filepath.FromSlash(f.Path))
	err := materializeFile(source, target, perm, mode)
	fellBack := (mode == Clone || mode == Hardlink) && errors.Is(err, ErrCloneUnsupported)
	if fellBack {
		err = copyFile(source, target, perm, true)
	}
	if mode == Hardlink && !fellBack {
		// The link shares the store file's mode, which CheckLinkable keeps at 0644.
		return false, err
	}
	if err != nil {
		return fellBack, err
	}
	// The umask may have narrowed perm, and a clone keeps the store file's mode; set it as Composer leaves it.
	if mode == Clone && !fellBack || perm&fsutil.Umask() != 0 {
		return fellBack, os.Chmod(target, perm)
	}
	return fellBack, nil
}
