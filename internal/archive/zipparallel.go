package archive

import (
	"archive/zip"
	"io"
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

// zipWorkers is how many entries of one archive are written at once, up to one more per filesPerWorker.
const (
	zipWorkers     = 8
	filesPerWorker = 64
)

// zipFile is a regular file entry ready to write.
type zipFile struct {
	entry *zip.File
	rel   string
	perm  fs.FileMode
}

// planZip checks every entry up front and returns the files and directories to write in any order. It
// returns false for an archive that needs the sequential path: one with symlinks, a name written twice,
// a file where a directory goes, an invalid entry, or more than the limits allow, so that path reports
// the same errors in the same order.
func (t *tree) planZip(files []*zip.File) ([]zipFile, []string, bool) {
	if len(files) > t.limits.MaxEntries {
		return nil, nil, false
	}
	var total uint64
	var plan []zipFile
	dirs := map[string]bool{}
	written := map[string]bool{}
	for _, f := range files {
		mode := f.Mode()
		if mode&fs.ModeSymlink != 0 {
			return nil, nil, false
		}
		rel, err := t.clean(f.Name)
		if err != nil {
			return nil, nil, false
		}
		if mode.IsDir() {
			if written[rel] {
				return nil, nil, false
			}
			for p := range ancestors(rel) {
				dirs[p] = true
			}
			continue
		}
		if rel == "" || written[rel] || dirs[rel] {
			return nil, nil, false
		}
		written[rel] = true
		for p := path.Dir(rel); p != "."; p = path.Dir(p) {
			if written[p] {
				return nil, nil, false
			}
			dirs[p] = true
		}
		total += f.UncompressedSize64
		perm := fs.FileMode(0o644)
		if mode&0o111 != 0 {
			perm = 0o755
		}
		plan = append(plan, zipFile{f, rel, perm})
	}
	// archive/zip fails an entry that inflates past its declared size, so this bounds what is written.
	if total > uint64(max(t.limits.MaxBytes, 0)) { // #nosec G115 -- not negative.
		return nil, nil, false
	}
	t.entries += len(files)
	sorted := slices.Sorted(func(yield func(string) bool) {
		for d := range dirs {
			if !yield(d) {
				return
			}
		}
	})
	return plan, sorted, true
}

// writeZip creates the planned directories, parents first, then writes the files on several workers. On
// failure it returns the error of the first failing entry in archive order.
func (t *tree) writeZip(plan []zipFile, dirs []string) error {
	for _, d := range dirs {
		if err := os.Mkdir(t.abs(d), 0o755); err != nil && !os.IsExist(err) {
			return err
		}
	}
	var written atomic.Int64
	err := inParallel(len(plan), func(i int) error {
		n, err := t.writeZipFile(plan[i])
		written.Add(n)
		return err
	})
	t.bytes += written.Load()
	return err
}

// writers bounds the entries written at once across every archive the process extracts, since each holds
// a decompressor and a copy buffer. Writes wait on the disk as much as on a CPU, so a 4-core machine still
// gains up to its 12 unpacking jobs' 48; past 64, a many-core machine adds memory and no speed.
var writers = make(chan struct{}, 64)

// inParallel runs work for 0..n-1 and returns the error of the lowest index. A large archive gets more
// goroutines, since it usually finishes last. Each waits for a writer, so archives share the writers, and
// one that starts while they are all busy gains its others as they free up; those still waiting when the
// work is all taken stop.
func inParallel(n int, work func(i int) error) error {
	errs := make([]error, n)
	var next atomic.Int64
	taken := make(chan struct{})
	var closeTaken sync.Once
	var wg sync.WaitGroup
	for range min(max(zipWorkers, n/filesPerWorker), runtime.GOMAXPROCS(0), n) {
		wg.Go(func() {
			select {
			case writers <- struct{}{}:
			case <-taken:
				return
			}
			defer func() { <-writers }()
			for i := int(next.Add(1)) - 1; i < n; i = int(next.Add(1)) - 1 {
				errs[i] = work(i)
			}
			closeTaken.Do(func() { close(taken) })
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func (t *tree) writeZipFile(f zipFile) (int64, error) {
	rc, err := f.entry.Open()
	if err != nil {
		return 0, err
	}
	defer func() { _ = rc.Close() }()
	target := t.abs(f.rel)
	out, err := os.OpenFile(filepath.Clean(target), os.O_WRONLY|os.O_CREATE|os.O_EXCL, f.perm)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, rc) // #nosec G110 -- planZip capped the declared sizes, which archive/zip enforces.
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return n, err
	}
	// The umask may have narrowed perm; tree.file leaves every file with its perm as well.
	if f.perm&fsutil.Umask() != 0 {
		return n, os.Chmod(target, f.perm)
	}
	return n, nil
}
