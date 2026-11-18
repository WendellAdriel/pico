// Package cache is Composer's Cache: a directory of files keyed by sanitized names, used for
// repository metadata, VCS mirrors and downloaded archives.
package cache

import (
	"crypto/rand"
	"crypto/sha1" // #nosec G505 -- Composer's cache API exposes SHA-1 checksums of cached files.
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Allowlists Composer uses for its caches.
const (
	DefaultAllowlist = "a-z0-9._"
	FilesAllowlist   = "a-z0-9_./"
	RepoAllowlist    = "a-z0-9.$~_"
)

// Output receives the cache's messages.
type Output interface {
	WriteErrorAt(v ui.Verbosity, message string)
}

// Cache is one cache directory.
type Cache struct {
	out      Output
	root     string
	allowed  [256]bool
	readOnly bool

	mu      sync.Mutex
	enabled *bool
	// Now is the clock for ages and garbage collection; nil uses time.Now.
	Now func() time.Time
}

var unusable = lazyregexp.New(`(^|[\\/])(\$null|nul|NUL|/dev/null)([\\/]|\n?$)`)

// IsUsable reports whether path can be a cache: not a null device such as /dev/null or NUL.
func IsUsable(path string) bool {
	return !unusable.MatchString(path)
}

// DirName is preg_replace('{[^a-z0-9.]}i', '-', $url), the cache folder name repositories derive
// from their URL. It works byte by byte, so K and ſ are not folded to ASCII letters.
func DirName(url string) string {
	b := []byte(url)
	for i, c := range b {
		alnum := 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
		if !alnum && c != '.' {
			b[i] = '-'
		}
	}
	return string(b)
}

// New returns the cache at dir. Names are reduced to the allowlist's bytes, matched without
// regard to case, and every other byte becomes "-".
func New(out Output, dir, allowlist string, readOnly bool) *Cache {
	c := &Cache{out: out, root: strings.TrimRight(dir, `/\`) + "/", readOnly: readOnly}
	for i := 0; i < len(allowlist); i++ {
		if i+2 < len(allowlist) && allowlist[i+1] == '-' {
			for b := allowlist[i]; b >= allowlist[i] && b <= allowlist[i+2]; b++ {
				c.allow(b)
				if b == 0xFF {
					break
				}
			}
			i += 2
			continue
		}
		c.allow(allowlist[i])
	}
	if !IsUsable(dir) {
		disabled := false
		c.enabled = &disabled
	}
	return c
}

func (c *Cache) allow(b byte) {
	c.allowed[b] = true
	if b >= 'a' && b <= 'z' {
		c.allowed[b-32] = true
	}
	if b >= 'A' && b <= 'Z' {
		c.allowed[b+32] = true
	}
}

// Root is the cache directory, with a trailing slash.
func (c *Cache) Root() string { return c.root }

// ReadOnly reports whether writes are skipped (cache-read-only).
func (c *Cache) ReadOnly() bool { return c.readOnly }

// SetReadOnly turns writes off or on.
func (c *Cache) SetReadOnly(readOnly bool) { c.readOnly = readOnly }

func (c *Cache) write(v ui.Verbosity, message string) {
	if c.out != nil {
		c.out.WriteErrorAt(v, message)
	}
}

func (c *Cache) notify(v ui.Verbosity, n ui.Notice) {
	if c.out != nil {
		ui.Report(c.out, v, n)
	}
}

func (c *Cache) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Enabled creates the directory on first use and reports whether the cache can be used.
func (c *Cache) Enabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.enabled != nil {
		return *c.enabled
	}
	enabled := true
	if !c.readOnly && ((!fsutil.IsDir(c.root) && os.MkdirAll(c.root, 0o777) != nil) || !fsutil.IsWritable(c.root)) {
		c.notify(ui.Normal, ui.Warning("<warning>Cannot create cache directory "+c.root+", or directory is not writable. Proceeding without cache. See also cache-read-only config if your filesystem is read-only.</warning>",
			"Running without a cache", ui.Escape("Pico can't create or write to "+c.root+"."),
			"On a read-only filesystem, set cache-read-only."))
		enabled = false
	}
	c.enabled = &enabled
	return enabled
}

// key reduces a name to the allowlist.
func (c *Cache) key(file string) string {
	b := []byte(file)
	for i, ch := range b {
		if !c.allowed[ch] {
			b[i] = '-'
		}
	}
	return string(b)
}

// Read returns a cached file's contents.
func (c *Cache) Read(file string) ([]byte, bool) {
	if !c.Enabled() {
		return nil, false
	}
	path := c.root + c.key(file)
	if !fsutil.Exists(path) {
		return nil, false
	}
	c.write(ui.Debug, "Reading "+path+" from cache")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	return data, true
}

// Write stores contents under file, replacing the old file atomically.
func (c *Cache) Write(file string, contents []byte) bool {
	c.mu.Lock()
	wasEnabled := c.enabled != nil && *c.enabled
	c.mu.Unlock()
	if !c.Enabled() || c.readOnly {
		return false
	}
	path := c.root + c.key(file)
	c.write(ui.Debug, "Writing "+path+" into cache")
	suffix := make([]byte, 5)
	_, _ = rand.Read(suffix)
	temp := path + hex.EncodeToString(suffix) + ".tmp"
	err := os.WriteFile(temp, contents, 0o666)
	if err == nil {
		if err = os.Rename(temp, path); err == nil {
			return true
		}
	}
	_ = os.Remove(temp)
	if wasEnabled {
		// The directory may have been removed since it was checked; check again once, as Composer does.
		c.mu.Lock()
		c.enabled = nil
		c.mu.Unlock()
		return c.Write(file, contents)
	}
	c.notify(ui.Debug, ui.Warning("<warning>Failed to write into cache: "+err.Error()+"</warning>", "Cache write failed", ui.Escape(err.Error())))
	return false
}

// CopyFrom stores a copy of source under file.
func (c *Cache) CopyFrom(file, source string) bool {
	if !c.Enabled() || c.readOnly {
		return false
	}
	path := c.root + c.key(file)
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return false
	}
	if !fsutil.Exists(source) {
		c.notify(ui.Normal, ui.Failure("<error>"+source+" does not exist, can not write into cache</error>", "Can't cache a missing file", ui.Escape(source+" does not exist.")))
	} else {
		c.write(ui.Debug, "Writing "+path+" into cache from "+source)
	}
	return copyFile(source, path) == nil
}

// CopyTo copies a cached file to target and marks it as recently used.
func (c *Cache) CopyTo(file, target string) bool {
	if !c.Enabled() {
		return false
	}
	path := c.root + c.key(file)
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	_ = os.Chtimes(path, c.now(), info.ModTime())
	c.write(ui.Debug, "Reading "+path+" from cache")
	return copyFile(path, target) == nil
}

// Remove deletes a cached file.
func (c *Cache) Remove(file string) bool {
	if !c.Enabled() || c.readOnly {
		return false
	}
	path := c.root + c.key(file)
	if !fsutil.Exists(path) {
		return false
	}
	return os.Remove(path) == nil
}

// Clear empties the cache directory.
func (c *Cache) Clear() bool {
	if !c.Enabled() || c.readOnly {
		return false
	}
	entries, err := os.ReadDir(c.root)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		_ = os.RemoveAll(filepath.Join(c.root, entry.Name()))
	}
	return true
}

// Age returns how long ago a cached file was written.
func (c *Cache) Age(file string) (time.Duration, bool) {
	if !c.Enabled() {
		return 0, false
	}
	info, err := os.Stat(c.root + c.key(file))
	if err != nil {
		return 0, false
	}
	age := c.now().Truncate(time.Second).Sub(info.ModTime().Truncate(time.Second))
	return max(age, -age), true
}

// GC deletes files older than ttl, then the least recently used files until the cache fits maxSize bytes.
func (c *Cache) GC(ttl time.Duration, maxSize int64) bool {
	if !c.Enabled() || c.readOnly {
		return false
	}
	expire := c.now().Add(-ttl).Truncate(time.Second)
	type entry struct {
		path   string
		size   int64
		access time.Time
	}
	var files, expired []entry
	var total int64
	_ = filepath.WalkDir(c.root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil //nolint:nilerr // unreadable entries are skipped, as Composer's Finder does.
		}
		if info, err := d.Info(); err == nil {
			e := entry{path, info.Size(), accessTime(info)}
			if info.ModTime().After(expire) {
				files = append(files, e)
				total += e.size
			} else {
				expired = append(expired, e)
			}
		}
		return nil
	})
	for _, f := range expired {
		_ = os.Remove(f.path)
	}
	if total > maxSize {
		slices.SortStableFunc(files, func(a, b entry) int { return a.access.Compare(b.access) })
		for _, f := range files {
			if total <= maxSize {
				break
			}
			total -= f.size
			_ = os.Remove(f.path)
		}
	}
	return true
}

// GCVCS deletes VCS mirrors, the cache's top-level directories, not changed within ttl.
func (c *Cache) GCVCS(ttl time.Duration) bool {
	if !c.Enabled() {
		return false
	}
	expire := c.now().Add(-ttl).Truncate(time.Second)
	entries, err := os.ReadDir(c.root)
	if err != nil {
		return true
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err == nil && entry.IsDir() && !info.ModTime().After(expire) {
			_ = os.RemoveAll(filepath.Join(c.root, entry.Name()))
		}
	}
	return true
}

// SHA1 returns the hex SHA-1 of a cached file.
func (c *Cache) SHA1(file string) (string, bool) {
	return c.sum(file, sha1.New()) // #nosec G401 -- see the import.
}

// SHA256 returns the hex SHA-256 of a cached file.
func (c *Cache) SHA256(file string) (string, bool) {
	return c.sum(file, sha256.New())
}

func (c *Cache) sum(file string, h hash.Hash) (string, bool) {
	if !c.Enabled() {
		return "", false
	}
	f, err := os.Open(c.root + c.key(file))
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	if _, err := io.Copy(h, f); err != nil {
		return "", false
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

func copyFile(source, target string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.Create(target)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return errors.Join(out.Close())
}
