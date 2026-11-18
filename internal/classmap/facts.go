package classmap

import (
	"crypto/sha256"
	"encoding/hex"
	"hash/maphash"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/WendellAdriel/pico/internal/filesig"
	"github.com/WendellAdriel/pico/internal/fsutil"
)

// Facts records what a scan learned from the filesystem: the state of each path it looked at, the real
// paths it resolved and the globs it expanded. A later run can check them to know that a scan would find
// the same thing. A nil *Facts records nothing.
type Facts struct {
	mu    sync.Mutex
	reals map[string]realFact
	globs map[string][]string
	// paths holds each path's stat state and content, spread over shards so parallel scans rarely wait.
	paths [factShards]factShard
	// since is when the scan started. A path changed this close to it could change again within the same
	// timestamp tick, so its filesig.Sig would not show it.
	since int64
}

type realFact struct {
	path string
	ok   bool
}

// factShards is how many locks the recorded paths are spread over.
const factShards = 64

type factShard struct {
	mu    sync.Mutex
	stats map[string]filesig.Sig
	// contents is what each file held ("f" and its SHA-256) or each folder listed ("d" and a digest of its
	// entries), which shows a path unchanged when its stat state differs, as after a reinstall.
	contents map[string]string
}

var factSeed = maphash.MakeSeed()

func newFacts(start time.Time) *Facts {
	f := &Facts{reals: map[string]realFact{}, globs: map[string][]string{}, since: start.UnixNano()}
	for i := range f.paths {
		f.paths[i] = factShard{stats: map[string]filesig.Sig{}, contents: map[string]string{}}
	}
	return f
}

func (f *Facts) shard(key string) *factShard {
	return &f.paths[maphash.String(factSeed, key)%factShards]
}

// eachPath calls visit for each path with a recorded stat state or content. stated reports whether sig
// was recorded.
func (f *Facts) eachPath(visit func(path string, sig filesig.Sig, stated bool, content string)) {
	for i := range f.paths {
		s := &f.paths[i]
		s.mu.Lock()
		for path, sig := range s.stats {
			visit(path, sig, true, s.contents[path])
		}
		for path, content := range s.contents {
			if _, ok := s.stats[path]; !ok {
				visit(path, filesig.Sig{}, false, content)
			}
		}
		s.mu.Unlock()
	}
}

// isRecent reports a time inside the window where a change might not move the timestamp: the kernel's
// coarse clock on nanosecond filesystems, or two seconds on filesystems that keep whole seconds or less.
func (f *Facts) isRecent(t int64) bool {
	if t%int64(time.Second) == 0 {
		return t >= f.since-int64(2*time.Second)
	}
	return t >= f.since-int64(20*time.Millisecond)
}

func (f *Facts) record(path string, sig filesig.Sig) {
	key := factKey(path)
	s := f.shard(key)
	s.mu.Lock()
	s.stats[key] = sig
	s.mu.Unlock()
}

// factKey names a folder the same with or without a trailing separator, as a walk and a check differ.
func factKey(path string) string {
	if trimmed := strings.TrimRight(path, `/\`); trimmed != "" {
		return trimmed
	}
	return path
}

// stat is os.Stat, recorded.
func (f *Facts) stat(path string) (fs.FileInfo, error) {
	info, err := os.Stat(path)
	if f == nil {
		return info, err
	}
	sig := filesig.Missing
	if err == nil {
		sig = filesig.Of(info)
	}
	f.record(path, sig)
	return info, err
}

// IsFile is fsutil.IsFile, recorded.
func (f *Facts) IsFile(path string) bool {
	info, err := f.stat(path)
	return err == nil && info.Mode().IsRegular()
}

// IsDir is fsutil.IsDir, recorded.
func (f *Facts) IsDir(path string) bool {
	info, err := f.stat(path)
	return err == nil && info.IsDir()
}

// Exists is fsutil.Exists, recorded.
func (f *Facts) Exists(path string) bool {
	_, err := f.stat(path)
	return err == nil
}

// Realpath is fsutil.Realpath, recorded. A path resolved before is answered from the record.
func (f *Facts) Realpath(path string) (string, bool) {
	if f == nil {
		return fsutil.Realpath(path)
	}
	f.mu.Lock()
	fact, ok := f.reals[path]
	f.mu.Unlock()
	if ok {
		return fact.path, fact.ok
	}
	real, resolved := fsutil.Realpath(path)
	f.mu.Lock()
	f.reals[path] = realFact{real, resolved}
	f.mu.Unlock()
	return real, resolved
}

// GlobDirs is fsutil.GlobDirs, recorded.
func (f *Facts) GlobDirs(pattern string) []string {
	matches := fsutil.GlobDirs(pattern)
	if f != nil {
		f.mu.Lock()
		f.globs[pattern] = slices.Clone(matches)
		f.mu.Unlock()
	}
	return matches
}

// content records what a file held or a folder listed.
func (f *Facts) content(path, content string) {
	if f == nil {
		return
	}
	key := factKey(path)
	s := f.shard(key)
	s.mu.Lock()
	s.contents[key] = content
	s.mu.Unlock()
}

// fileContent is the content fact of a file with this SHA-256.
func fileContent(sum digest) string { return "f" + hex.EncodeToString(sum[:]) }

// listingContent is the content fact of a folder with these entries.
func listingContent(entries []fs.DirEntry) string {
	lines := make([]string, len(entries))
	for i, entry := range entries {
		lines[i] = entry.Type().String() + " " + entry.Name()
	}
	slices.Sort(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return "d" + hex.EncodeToString(sum[:])
}

// currentListing is the content fact of the folder at path now, or "" when it cannot be read.
func currentListing(path string) string {
	entries, err := os.ReadDir(path)
	if err != nil {
		return ""
	}
	return listingContent(entries)
}
