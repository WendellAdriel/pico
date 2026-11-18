package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/ui"
)

// Entry is one package tree in the store: what Pico needs to recreate it, without its file contents.
type Entry struct {
	Integrity string `json:"integrity"`
	Files     []File `json:"files"`
	// Dirs lists directories with no files below them, which the file list cannot imply.
	Dirs []string `json:"dirs,omitempty"`
}

// File is a regular file or a symlink in a package tree. Paths use forward slashes.
type File struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256,omitempty"`
	Size   int64  `json:"size,omitempty"`
	Exec   bool   `json:"exec,omitempty"`
	Link   string `json:"link,omitempty"`
}

// IntegrityError means a package tree is not the one a lock or a caller expected.
type IntegrityError struct {
	Expected, Actual string
}

func (e *IntegrityError) Card() ui.Card {
	return ui.Card{Tone: ui.ToneError, Title: "Package files don't match the lock file", Body: []string{
		ui.Escape("Pico expected " + e.Expected + " and got " + e.Actual + "."),
		"The download may be damaged, or the package changed after it was locked.",
	}}
}

func (e *IntegrityError) Error() string {
	return fmt.Sprintf("the package's files do not match its integrity value: expected %s, got %s", e.Expected, e.Actual)
}

// Import moves the tree at dir into the store and removes dir. dir must come from TempDir. When expected
// is set, a tree with another integrity is rejected and nothing is published.
func (s *Store) Import(dir, expected string) (*Entry, error) {
	defer func() { _ = os.RemoveAll(dir) }()
	entry, err := scan(dir)
	if err != nil {
		return nil, err
	}
	if expected != "" && entry.Integrity != expected {
		return nil, &IntegrityError{Expected: expected, Actual: entry.Integrity}
	}
	if err := entry.validate(); err != nil {
		return nil, err
	}
	err = parallel(len(entry.Files), importWorkers, func(i int) error {
		f := entry.Files[i]
		if f.Link != "" {
			return nil
		}
		return s.publishFile(filepath.Join(dir, filepath.FromSlash(f.Path)), f.SHA256)
	})
	if err != nil {
		return nil, err
	}
	return s.publishEntry(entry)
}

// importWorkers is how many files of one package are hashed or published at once.
const importWorkers = 8

// scan hashes every file below dir and builds its entry.
func scan(dir string) (*Entry, error) {
	entry := &Entry{}
	var lines []string
	hasFiles := map[string]bool{}
	var dirs []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if strings.ContainsAny(rel, "\n\x00") {
			return fmt.Errorf("%q: file names with newlines cannot be stored", rel)
		}
		switch {
		case d.IsDir():
			dirs = append(dirs, rel)
			return nil
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			entry.Files = append(entry.Files, File{Path: rel, Link: filepath.ToSlash(target)})
			lines = append(lines, treeLine(linkSum(target), rel))
		case d.Type().IsRegular():
			info, err := d.Info()
			if err != nil {
				return err
			}
			// Hashed below, in parallel.
			entry.Files = append(entry.Files, File{Path: rel, Size: info.Size(), Exec: info.Mode()&0o111 != 0})
		default:
			return fmt.Errorf("%s: unsupported file type %v", rel, d.Type())
		}
		for parent := path.Dir(rel); parent != "." && !hasFiles[parent]; parent = path.Dir(parent) {
			hasFiles[parent] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = parallel(len(entry.Files), importWorkers, func(i int) error {
		f := &entry.Files[i]
		if f.Link != "" {
			return nil
		}
		sum, err := fileSum(filepath.Join(dir, filepath.FromSlash(f.Path)))
		f.SHA256 = sum
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, f := range entry.Files {
		if f.Link == "" {
			lines = append(lines, treeLine(f.SHA256, f.Path))
		}
	}
	for _, d := range dirs {
		if !hasFiles[d] {
			entry.Dirs = append(entry.Dirs, d)
		}
	}
	entry.Integrity = hashLines(lines)
	return entry, nil
}

// publishFile moves a staged file to its content address. When the address is taken, the staged copy
// is dropped: the same name always means the same bytes.
func (s *Store) publishFile(staged, sum string) error {
	target := s.filePath(sum)
	if _, err := os.Lstat(target); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if err := os.Chmod(staged, 0o644); err != nil {
		return err
	}
	if err := seal(staged, sum); err != nil {
		return err
	}
	return renameUnlessPresent(staged, target)
}

// renameUnlessPresent publishes from at to, treating a target another process published first as
// success. Windows refuses to replace a file that a reader has open, which this also covers.
func renameUnlessPresent(from, to string) error {
	err := os.Rename(from, to)
	if err == nil {
		return nil
	}
	if _, statErr := os.Lstat(to); statErr == nil {
		_ = os.Remove(from)
		return nil
	}
	return err
}

// ID names the entry's index: its integrity, plus a digest of its executable paths when it has any, so
// trees with the same files but other execute bits each keep their own bits.
func (e *Entry) ID() string {
	var executables []string
	for _, f := range e.Files {
		if f.Exec {
			executables = append(executables, f.Path)
		}
	}
	if len(executables) == 0 {
		return e.Integrity
	}
	slices.Sort(executables)
	sum := sha256.Sum256([]byte(strings.Join(executables, "\n")))
	return e.Integrity + ".x" + hex.EncodeToString(sum[:8])
}

// IntegrityOf returns the tree hash an index ID starts with.
func IntegrityOf(id string) string {
	integrity, _, _ := strings.Cut(id, ".")
	return integrity
}

// Entry loads the package tree with this index ID and checks its paths before anything uses them.
func (s *Store) Entry(id string) (*Entry, bool, error) {
	p, err := s.packagePath(id)
	if err != nil {
		return nil, false, err
	}
	var entry Entry
	ok, err := readRecord(p, &entry)
	if !ok || err != nil {
		return nil, false, err
	}
	if entry.ID() != id {
		return nil, false, fmt.Errorf("%s: the index names another package (%s)", p, entry.ID())
	}
	if err := entry.validate(); err != nil {
		return nil, false, fmt.Errorf("%s: %w", p, err)
	}
	return &entry, true, nil
}

// Touch records that a package was used at the given time, which prune reads.
func (s *Store) Touch(id string, at time.Time) error {
	p, err := s.packagePath(id)
	if err != nil {
		return err
	}
	return os.Chtimes(p, at, at)
}

// validate rejects paths that would leave the target directory, and writes through a symlink.
func (e *Entry) validate() error {
	links := map[string]bool{}
	for _, f := range e.Files {
		if f.Link != "" {
			links[f.Path] = true
		}
	}
	check := func(rel string) error {
		if rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, `\`) || path.Clean(rel) != rel || rel == ".." || strings.HasPrefix(rel, "../") || (len(rel) > 1 && rel[1] == ':') {
			return fmt.Errorf("unsafe path %q", rel)
		}
		for parent := path.Dir(rel); parent != "."; parent = path.Dir(parent) {
			if links[parent] {
				return fmt.Errorf("path %q goes through a symlink", rel)
			}
		}
		return nil
	}
	for _, f := range e.Files {
		if err := check(f.Path); err != nil {
			return err
		}
		if f.Link == "" && len(f.SHA256) != sha256.Size*2 {
			return fmt.Errorf("file %q has no content hash", f.Path)
		}
		if f.Link != "" {
			resolved := path.Join(path.Dir(f.Path), f.Link)
			if strings.HasPrefix(f.Link, "/") || resolved == ".." || strings.HasPrefix(resolved, "../") || (len(f.Link) > 1 && f.Link[1] == ':') {
				return fmt.Errorf("symlink %q leaves the package", f.Path)
			}
		}
	}
	for _, d := range e.Dirs {
		if err := check(d); err != nil {
			return err
		}
	}
	return nil
}

// treeHash recomputes the integrity from the file list, to check an index that came from elsewhere.
func (e *Entry) treeHash() string {
	lines := make([]string, 0, len(e.Files))
	for _, f := range e.Files {
		sum := f.SHA256
		if f.Link != "" {
			sum = linkSum(f.Link)
		}
		lines = append(lines, treeLine(sum, f.Path))
	}
	return hashLines(lines)
}

// verifyFile reports whether the stored file still has the content its name promises.
func (s *Store) verifyFile(sum string) (bool, error) {
	f, err := os.Open(s.filePath(sum))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, err
	}
	return hex.EncodeToString(h.Sum(nil)) == sum, nil
}

func sortedUnique(values []string) []string {
	slices.Sort(values)
	return slices.Compact(values)
}

// ReadFile returns the content of one regular file of an entry, such as the package's composer.json.
func (s *Store) ReadFile(entry *Entry, path string) ([]byte, error) {
	for _, f := range entry.Files {
		if f.Path == path && f.Link == "" {
			return os.ReadFile(s.filePath(f.SHA256)) // #nosec G304 -- a content-addressed store file.
		}
	}
	return nil, fmt.Errorf("%s: %w", path, fs.ErrNotExist)
}
