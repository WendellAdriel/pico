package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/WendellAdriel/pico/internal/fsutil"
)

// errNoAnonymous means the platform or filesystem cannot create unnamed files.
var errNoAnonymous = errors.New("unnamed files are not supported")

// Builder adds a package tree to the store file by file as an archive is read, so the tree is never
// written out and read back. File and Dir may be called from several goroutines.
type Builder struct {
	// Inspect, when set, sees the content of the files it wants as they are stored.
	Inspect Inspector

	s     *Store
	mu    sync.Mutex
	files []File
	dirs  []string
}

// Inspector reads chosen files of a package tree while a Builder stores them.
type Inspector interface {
	Wants(rel string) bool
	Inspect(sha256Hex string, content []byte)
}

// Builder starts a package tree.
func (s *Store) Builder() *Builder {
	return &Builder{s: s}
}

// File stores the content r yields as the regular file rel.
func (b *Builder) File(rel string, exec bool, r io.Reader) error {
	if strings.ContainsAny(rel, "\n\x00") {
		return fmt.Errorf("%q: file names with newlines cannot be stored", rel)
	}
	var content []byte
	if b.Inspect != nil && b.Inspect.Wants(rel) {
		var err error
		if content, err = io.ReadAll(r); err != nil {
			return err
		}
		r = bytes.NewReader(content)
	}
	sum, size, err := b.s.writeBlob(r)
	if err != nil {
		return err
	}
	if content != nil {
		b.Inspect.Inspect(sum, content)
	}
	b.mu.Lock()
	b.files = append(b.files, File{Path: rel, SHA256: sum, Size: size, Exec: exec})
	b.mu.Unlock()
	return nil
}

// copyBuffers carry the bytes of stored files from the archive to the store.
var copyBuffers = sync.Pool{New: func() any { return new([32 << 10]byte) }}

// Dir records the directory rel, which matters only when no file lands below it.
func (b *Builder) Dir(rel string) {
	b.mu.Lock()
	b.dirs = append(b.dirs, rel)
	b.mu.Unlock()
}

// Finish publishes the tree's index, as Import does. Its files are already in the store, where prune
// removes them if a mismatch leaves them unused.
func (b *Builder) Finish(expected string) (*Entry, error) {
	entry := &Entry{Files: b.files}
	// The order scan's directory walk gives, so both build the same index.
	slices.SortFunc(entry.Files, func(x, y File) int { return walkOrder(x.Path, y.Path) })
	slices.SortFunc(b.dirs, walkOrder)
	hasFiles := map[string]bool{}
	lines := make([]string, 0, len(entry.Files))
	for _, f := range entry.Files {
		lines = append(lines, treeLine(f.SHA256, f.Path))
		for parent := path.Dir(f.Path); parent != "." && !hasFiles[parent]; parent = path.Dir(parent) {
			hasFiles[parent] = true
		}
	}
	for _, d := range slices.Compact(b.dirs) {
		if !hasFiles[d] {
			entry.Dirs = append(entry.Dirs, d)
		}
	}
	entry.Integrity = hashLines(lines)
	if expected != "" && entry.Integrity != expected {
		return nil, &IntegrityError{Expected: expected, Actual: entry.Integrity}
	}
	if err := entry.validate(); err != nil {
		return nil, err
	}
	return b.s.publishEntry(entry)
}

// walkOrder compares paths as filepath.WalkDir visits them: a directory's contents come right after it.
func walkOrder(x, y string) int {
	return strings.Compare(strings.ReplaceAll(x, "/", "\x00"), strings.ReplaceAll(y, "/", "\x00"))
}

// writeBlob stores r's content at its content address and returns its hash and size.
func (s *Store) writeBlob(r io.Reader) (string, int64, error) {
	if f, err := openAnonymous(filepath.Join(s.root, "tmp")); err == nil {
		return s.writeAnonymous(f, r)
	} else if !errors.Is(err, errNoAnonymous) {
		return "", 0, err
	}
	f, err := os.CreateTemp(filepath.Join(s.root, "tmp"), "blob-")
	if err != nil {
		return "", 0, err
	}
	staged := f.Name()
	sum, size, err := copySum(f, r)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = s.publishFile(staged, sum)
	}
	// publishFile leaves the staged copy behind when the content was already stored.
	_ = os.Remove(staged)
	if err != nil {
		return "", 0, err
	}
	return sum, size, nil
}

// writeAnonymous fills a file with no name yet, seals it, and links it at its content address.
func (s *Store) writeAnonymous(f *os.File, r io.Reader) (string, int64, error) {
	defer func() { _ = f.Close() }()
	sum, size, err := copySum(f, r)
	if err != nil {
		return "", 0, err
	}
	if s.anonymousNeedsChmod(f) {
		if err := f.Chmod(0o644); err != nil {
			return "", 0, err
		}
	}
	target := s.filePath(sum)
	if err := s.ensureShard(sum); err != nil {
		return "", 0, err
	}
	if err := linkAnonymous(f, sum, target); err != nil && !errors.Is(err, os.ErrExist) {
		return "", 0, err
	}
	return sum, size, nil
}

// anonymousNeedsChmod reports whether f, an unnamed file opened as 0644, needs a chmod to be 0644. The
// umask decides, unless a default ACL on tmp/ sets the mode instead, which the first file shows.
func (s *Store) anonymousNeedsChmod(f *os.File) bool {
	if fsutil.Umask()&0o644 != 0 || s.anonymousChmod.Load() {
		return true
	}
	if !s.anonymousChecked.Load() {
		if info, err := f.Stat(); err != nil || info.Mode().Perm() != 0o644 {
			s.anonymousChmod.Store(true)
			return true
		}
		s.anonymousChecked.Store(true)
	}
	return false
}

func copySum(w io.Writer, r io.Reader) (string, int64, error) {
	h := sha256.New()
	buf := copyBuffers.Get().(*[32 << 10]byte)
	defer copyBuffers.Put(buf)
	n, err := io.CopyBuffer(io.MultiWriter(w, h), r, buf[:])
	return hex.EncodeToString(h.Sum(nil)), n, err
}

// publishEntry writes the index of a tree whose files are in the store, unless another process did.
func (s *Store) publishEntry(entry *Entry) (*Entry, error) {
	target, err := s.packagePath(entry.ID())
	if err != nil {
		return nil, err
	}
	if stored, found, err := s.Entry(entry.ID()); err != nil || found {
		return stored, err
	}
	if err := s.publishJSON(target, entry); err != nil {
		return nil, err
	}
	return entry, nil
}
