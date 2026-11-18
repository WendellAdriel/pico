package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

// MaterializeParallel is Materialize with the files spread over workers. Directories and symlinks are
// made first, in walk order, so every worker only ever writes into a directory that already exists.
func MaterializeParallel(src, dst string, mode Mode, workers int) error {
	if workers < 1 {
		return fmt.Errorf("workers must be at least 1, got %d", workers)
	}
	type job struct {
		from, to string
		perm     fs.FileMode
	}
	var jobs []job
	err := filepath.WalkDir(src, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		switch {
		case entry.IsDir():
			return os.MkdirAll(target, 0o755)
		case entry.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target) // #nosec G122 -- walks Pico's own store; root-scoped materialization is Phase 7 work.
		case !entry.Type().IsRegular():
			return fmt.Errorf("%s: unsupported file type %v", path, entry.Type())
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		jobs = append(jobs, job{path, target, info.Mode().Perm() | 0o200})
		return nil
	})
	if err != nil {
		return err
	}

	next := make(chan job)
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range next {
				if err := materializeFile(j.from, j.to, j.perm, mode); err != nil {
					errs <- err
					for range next {
					}
					return
				}
			}
		}()
	}
	for _, j := range jobs {
		next <- j
	}
	close(next)
	wg.Wait()
	close(errs)
	return errors.Join(collect(errs)...)
}

func collect(errs <-chan error) []error {
	var all []error
	for err := range errs {
		all = append(all, err)
	}
	return all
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
