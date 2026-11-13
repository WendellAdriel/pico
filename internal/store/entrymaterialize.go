package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
)

// CloneOrCopy is the safe default mode for this OS (decision 0005): copy_file_range on Linux, which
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
	if err := os.Mkdir(dst, 0o755); err != nil {
		return Report{}, err
	}
	for _, d := range entry.Dirs {
		if err := os.MkdirAll(filepath.Join(dst, filepath.FromSlash(d)), 0o755); err != nil {
			return Report{}, err
		}
	}
	var report Report
	var links []File
	jobs := make(chan File)
	var fallbacks atomic.Int64
	var mu sync.Mutex
	var errs []error
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for f := range jobs {
				fellBack, err := s.materializeOne(f, dst, mode)
				if fellBack {
					fallbacks.Add(1)
				}
				if err != nil {
					mu.Lock()
					errs = append(errs, err)
					mu.Unlock()
				}
			}
		})
	}
	for _, f := range entry.Files {
		if f.Link != "" {
			links = append(links, f)
			continue
		}
		if err := os.MkdirAll(filepath.Join(dst, filepath.Dir(filepath.FromSlash(f.Path))), 0o755); err != nil {
			close(jobs)
			wg.Wait()
			return report, err
		}
		jobs <- f
		report.Files++
	}
	close(jobs)
	wg.Wait()
	report.Fallbacks = int(fallbacks.Load())
	if err := errors.Join(errs...); err != nil {
		return report, err
	}
	for _, l := range links {
		target := filepath.Join(dst, filepath.FromSlash(l.Path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return report, err
		}
		if err := os.Symlink(filepath.FromSlash(l.Link), target); err != nil {
			return report, err
		}
		report.Links++
	}
	return report, nil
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
	if mode == Clone && errors.Is(err, ErrCloneUnsupported) {
		return true, copyFile(source, target, perm, true)
	}
	if err != nil {
		return false, err
	}
	// The umask may have narrowed perm, and a clone keeps the store file's mode; set it as Composer leaves it.
	return false, os.Chmod(target, perm)
}
