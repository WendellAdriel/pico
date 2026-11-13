package archive

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// maxLinkDepth matches Linux's MAXSYMLINKS.
const maxLinkDepth = 40

// tree writes archive entries below root. Names are cleaned and confined to root, nothing is written
// through a symlink the archive created, and the totals stay within the limits.
type tree struct {
	root    string
	limits  Limits
	entries int
	bytes   int64
	links   map[string]bool
}

func newTree(root string, limits Limits) *tree {
	return &tree{root: root, limits: limits, links: map[string]bool{}}
}

// clean turns an entry name into a slash-separated path relative to the root. An empty result is the
// root itself. Backslashes count as separators, as Windows tools write them.
func (t *tree) clean(name string) (string, error) {
	if len(name) > t.limits.MaxPath {
		return "", &UnsafeEntryError{truncate(name), fmt.Sprintf("the path is longer than %d bytes", t.limits.MaxPath)}
	}
	if strings.ContainsRune(name, 0) {
		return "", &UnsafeEntryError{name, "the path contains a NUL byte"}
	}
	slashed := strings.ReplaceAll(name, `\`, "/")
	if strings.HasPrefix(slashed, "/") || hasDrive(slashed) {
		return "", &UnsafeEntryError{name, "the path is absolute"}
	}
	var parts []string
	for _, part := range strings.Split(slashed, "/") {
		switch part {
		case "", ".":
		case "..":
			return "", &UnsafeEntryError{name, "the path leaves the target directory"}
		default:
			parts = append(parts, part)
		}
	}
	rel := strings.Join(parts, "/")
	// Checked again after cleaning, because "./C:" only becomes a drive path once "./" is gone.
	if hasDrive(rel) || (runtime.GOOS == "windows" && strings.ContainsRune(rel, ':')) {
		return "", &UnsafeEntryError{name, "the path names a drive or a Windows stream"}
	}
	for prefix := range ancestors(rel) {
		if t.links[prefix] {
			return "", &UnsafeEntryError{name, "the path goes through a symlink in the archive"}
		}
	}
	return rel, nil
}

func hasDrive(name string) bool {
	return len(name) >= 2 && name[1] == ':' && (name[0]|0x20) >= 'a' && (name[0]|0x20) <= 'z'
}

func truncate(name string) string {
	if len(name) > 80 {
		return name[:80] + "..."
	}
	return name
}

// ancestors yields rel and each of its parent paths.
func ancestors(rel string) func(func(string) bool) {
	return func(yield func(string) bool) {
		for p := rel; p != "" && p != "."; p = path.Dir(p) {
			if !yield(p) {
				return
			}
		}
	}
}

func (t *tree) count() error {
	t.entries++
	if t.entries > t.limits.MaxEntries {
		return fmt.Errorf("%w: more than %d entries", ErrLimit, t.limits.MaxEntries)
	}
	return nil
}

func (t *tree) dir(name string) error {
	rel, err := t.clean(name)
	if err != nil {
		return err
	}
	if err := t.count(); err != nil {
		return err
	}
	return os.MkdirAll(t.abs(rel), 0o755)
}

// file writes r to name. Every file is owner-writable and only the executable bit of mode is kept.
func (t *tree) file(name string, mode fs.FileMode, r io.Reader) error {
	rel, err := t.clean(name)
	if err != nil {
		return err
	}
	if rel == "" {
		return &UnsafeEntryError{name, "the entry has no file name"}
	}
	if err := t.count(); err != nil {
		return err
	}
	target := t.abs(rel)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	perm := fs.FileMode(0o644)
	if mode&0o111 != 0 {
		perm = 0o755
	}
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	budget := t.limits.MaxBytes - t.bytes
	n, err := io.Copy(out, io.LimitReader(r, budget+1))
	t.bytes += n
	closeErr := out.Close()
	if err != nil {
		return err
	}
	if n > budget {
		return fmt.Errorf("%w: more than %d bytes", ErrLimit, t.limits.MaxBytes)
	}
	if closeErr != nil {
		return closeErr
	}
	// An existing file keeps its old mode through O_TRUNC, so a duplicate entry sets it again.
	return os.Chmod(target, perm)
}

// symlink creates a link whose target stays inside the root. checkLinks confirms that again once every
// link exists, because a target can pass through other links.
func (t *tree) symlink(name, target string) error {
	rel, err := t.clean(name)
	if err != nil {
		return err
	}
	if rel == "" {
		return &UnsafeEntryError{name, "the entry has no file name"}
	}
	slashed := strings.ReplaceAll(target, `\`, "/")
	if target == "" || strings.ContainsRune(target, 0) || strings.HasPrefix(slashed, "/") || hasDrive(slashed) {
		return &UnsafeEntryError{name, fmt.Sprintf("the symlink target %q is not a relative path", target)}
	}
	if resolved := path.Join(path.Dir(rel), slashed); resolved == ".." || strings.HasPrefix(resolved, "../") {
		return &UnsafeEntryError{name, fmt.Sprintf("the symlink target %q leaves the target directory", target)}
	}
	if err := t.count(); err != nil {
		return err
	}
	abs := t.abs(rel)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return err
	}
	if info, err := os.Lstat(abs); err == nil && !info.IsDir() {
		if err := os.Remove(abs); err != nil {
			return err
		}
	}
	if err := os.Symlink(filepath.FromSlash(slashed), abs); err != nil {
		return err
	}
	t.links[rel] = true
	return nil
}

func (t *tree) abs(rel string) string {
	return filepath.Join(t.root, filepath.FromSlash(rel))
}

// checkLinks resolves every symlink in the tree, following link chains, and fails when one leads out of
// the root. It walks the tree instead of t.links so it also covers what external tools extracted.
func (t *tree) checkLinks() error {
	return filepath.WalkDir(t.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&fs.ModeSymlink == 0 {
			return err
		}
		rel, err := filepath.Rel(t.root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if err := t.confined(rel); err != nil {
			return &UnsafeEntryError{rel, err.Error()}
		}
		return nil
	})
}

var errEscapes = errors.New("the symlink leads out of the target directory")

// confined resolves rel inside the root one component at a time, as the kernel would, and fails when
// the resolution climbs above the root or meets an absolute target. Missing components are fine.
func (t *tree) confined(rel string) error {
	pending := strings.Split(rel, "/")
	var resolved []string
	depth := 0
	for len(pending) > 0 {
		part := pending[0]
		pending = pending[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if len(resolved) == 0 {
				return errEscapes
			}
			resolved = resolved[:len(resolved)-1]
			continue
		}
		current := append(resolved, part)
		target, err := os.Readlink(t.abs(strings.Join(current, "/")))
		if err != nil {
			// Not a link, or missing: either way the path stays where it is.
			resolved = current
			continue
		}
		depth++
		if depth > maxLinkDepth {
			return errors.New("too many levels of symlinks")
		}
		slashed := filepath.ToSlash(target)
		if strings.HasPrefix(slashed, "/") || hasDrive(slashed) || filepath.IsAbs(target) {
			return errEscapes
		}
		pending = append(strings.Split(slashed, "/"), pending...)
	}
	return nil
}
