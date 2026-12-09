package classmap

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/WendellAdriel/pico/internal/filesig"
	"github.com/WendellAdriel/pico/internal/fsutil"
)

// Result is what a dump produced: the digest of each file it wrote, the messages it printed and the PSR
// violations it found. Key names the inputs it was made from.
type Result struct {
	Key        string
	Outputs    map[string]digest
	Messages   []string
	Violations []string
	// Classes counts the dump's classes, and Ambiguous reports duplicate classes or path casings,
	// filtered or not as the dump's strict-ambiguous option asked.
	Classes   int
	Ambiguous bool
	// Contents holds each output's bytes by digest, kept so a reinstall can restore them.
	Contents map[digest]string
}

type savedResult struct {
	*Result
	// facts are the paths the dump looked at, with their stat state and content when known.
	facts []savedFact
	reals map[string]realFact
	globs map[string][]string
}

type savedFact struct {
	path, sig, content string
}

// HasResult reports whether the cache holds a previous dump's result, whose table knows the classes of
// the files that dump read.
func (c *Cache) HasResult() bool {
	return c != nil && c.saved != nil
}

// Reuse returns the saved result when it was made from inputs with this key, every fact it read still
// holds, and every file it wrote holds what it wrote or can be restored. A fact holds when its path's
// stat state is unchanged or, after a reinstall, its content is.
func (c *Cache) Reuse(key string) (*Result, bool) {
	if c == nil || key == "" || c.saved == nil || c.saved.Key != key {
		return nil, false
	}
	refreshed, ok := c.holds()
	if !ok || !c.restoreOutputs() {
		return nil, false
	}
	c.reused = true
	if refreshed != nil {
		// The states changed but not what they hold: keep the new states, so the next run needs no reads.
		c.saved.facts = refreshed
		c.resave = true
	}
	return c.saved.Result, true
}

// Unchanged reports whether the saved result has this key and every fact it read keeps its stat state, so
// Reuse would return it without reading a file or writing the cache.
func (c *Cache) Unchanged(key string) bool {
	if c == nil || key == "" || c.saved == nil || c.saved.Key != key {
		return false
	}
	refreshed, ok := c.holds()
	return ok && refreshed == nil
}

// Key is the key of the result this run saved or reused, or "" without one.
func (c *Cache) Key() string {
	switch {
	case c == nil:
		return ""
	case c.reused:
		return c.saved.Key
	case c.result != nil:
		return c.result.Key
	}
	return ""
}

// holds checks the saved facts in parallel. When a file this run did not write had to be read to hold
// and got a new state, it returns every fact with its current state, which is left out when too recent to
// trust, so the next run checks content again.
func (c *Cache) holds() ([]savedFact, bool) {
	s := c.saved
	var checks []func() bool
	for pattern, matches := range s.globs {
		checks = append(checks, func() bool { return slices.Equal(fsutil.GlobDirs(pattern), matches) })
	}
	for path, fact := range s.reals {
		checks = append(checks, func() bool {
			real, ok := fsutil.Realpath(path)
			return ok == fact.ok && real == fact.path
		})
	}
	current := slices.Clone(s.facts)
	var changed atomic.Bool
	const chunk = 256
	for lo := 0; lo < len(current); lo += chunk {
		checks = append(checks, func() bool {
			for i := lo; i < min(lo+chunk, len(current)); i++ {
				fact := &current[i]
				sig := currentSig(fact.path)
				state := sig.String()
				if state == fact.sig {
					continue
				}
				if !c.sameContent(fact.path, fact.content) {
					return false
				}
				if c.facts.isRecent(sig.Mtime) || c.facts.isRecent(sig.Ctime) {
					state = ""
				}
				// Only a file read saves enough to pay for saving: this run's own files and directory listings
				// are checked without one.
				if _, written := c.sums[filepath.Clean(fact.path)]; !written && strings.HasPrefix(fact.content, "f") && fact.sig != state {
					changed.Store(true)
				}
				fact.sig = state
			}
			return true
		})
	}
	if !runChecks(checks) {
		return nil, false
	}
	if !changed.Load() {
		return nil, true
	}
	return current, true
}

// sameContent reports whether path still holds the recorded content, using the hash of a file this run
// wrote instead of reading it.
func (c *Cache) sameContent(path, content string) bool {
	switch {
	case strings.HasPrefix(content, "f"):
		if sum, ok := c.sums[filepath.Clean(path)]; ok {
			return fileContent(sum) == content
		}
		data, err := os.ReadFile(path) // #nosec G304 -- a file the previous dump read.
		return err == nil && fileContent(sha256.Sum256(data)) == content
	case strings.HasPrefix(content, "d"):
		return currentListing(path) == content
	}
	return false
}

// restoreOutputs checks each file the saved result wrote, and writes back the ones that are missing or
// changed from the copies kept with the cache.
func (c *Cache) restoreOutputs() bool {
	for path, want := range c.saved.Outputs {
		data, err := os.ReadFile(path) // #nosec G304 -- a file the previous dump wrote.
		if err == nil && sha256.Sum256(data) == want {
			continue
		}
		kept, err := os.ReadFile(c.blobPath(want))
		if err != nil || sha256.Sum256(kept) != want {
			return false
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil { // #nosec G301 -- the umask applies.
			return false
		}
		if err := fsutil.SafeFilePutContents(path, kept, 0o666); err != nil {
			return false
		}
	}
	return true
}

// blobPath is where the copy of an output with this digest is kept.
func (c *Cache) blobPath(sum digest) string {
	return filepath.Join(filepath.Dir(c.path), "outputs", hex.EncodeToString(sum[:]))
}

// runChecks runs the checks on every CPU and reports whether all passed.
func runChecks(checks []func() bool) bool {
	var next atomic.Int64
	var failed atomic.Bool
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), len(checks)) {
		wg.Go(func() {
			for i := int(next.Add(1)) - 1; i < len(checks) && !failed.Load(); i = int(next.Add(1)) - 1 {
				if !checks[i]() {
					failed.Store(true)
				}
			}
		})
	}
	wg.Wait()
	return !failed.Load()
}

func currentSig(path string) filesig.Sig {
	info, err := os.Stat(path)
	if err != nil {
		return filesig.Missing
	}
	return filesig.Of(info)
}

// Remember keeps the result of this run's dump for the next one.
func (c *Cache) Remember(result *Result) {
	if c != nil {
		c.result = result
	}
}

// recorded is this run's result with the facts it depended on, or nil when one cannot be checked later.
// A path changed too recently for its stat state to show another change is kept by content alone, and
// the next run checks it by content.
func (c *Cache) recorded() *savedResult {
	saved := &savedResult{Result: c.result, reals: c.facts.reals, globs: c.facts.globs}
	complete := true
	c.facts.eachPath(func(path string, state filesig.Sig, stated bool, content string) {
		sig := ""
		if stated && !c.facts.isRecent(state.Mtime) && !c.facts.isRecent(state.Ctime) {
			sig = state.String()
		}
		if sig == "" && content == "" {
			complete = false
		}
		saved.facts = append(saved.facts, savedFact{path, sig, content})
	})
	if !complete {
		return nil
	}
	return saved
}

// keepOutputs stores a copy of each output, so a reinstall can restore it, and drops copies no output
// needs any more.
func (c *Cache) keepOutputs() error {
	dir := filepath.Join(filepath.Dir(c.path), "outputs")
	if err := os.MkdirAll(dir, 0o777); err != nil { // #nosec G301 -- the umask applies.
		return err
	}
	keep := map[string]bool{}
	for sum, content := range c.result.Contents {
		keep[hex.EncodeToString(sum[:])] = true
		if _, err := os.Stat(c.blobPath(sum)); err == nil {
			continue
		}
		if err := fsutil.SafeFilePutContents(c.blobPath(sum), []byte(content), 0o666); err != nil {
			return err
		}
	}
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if !keep[entry.Name()] {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
	return nil
}

func (c *Cache) writeSaved(b *strings.Builder, saved *savedResult) {
	for _, fact := range saved.facts {
		b.WriteString("P\t")
		b.WriteString(quote(fact.path))
		b.WriteByte('\t')
		b.WriteString(fact.sig)
		b.WriteByte('\t')
		b.WriteString(fact.content)
		b.WriteByte('\n')
	}
	for path, fact := range saved.reals {
		ok := "0"
		if fact.ok {
			ok = "1"
		}
		b.WriteString("R\t" + quote(path) + "\t" + quote(fact.path) + "\t" + ok + "\n")
	}
	for pattern, matches := range saved.globs {
		b.WriteString("G\t" + quote(pattern))
		for _, match := range matches {
			b.WriteString("\t" + quote(match))
		}
		b.WriteByte('\n')
	}
	for path, sum := range saved.Outputs {
		b.WriteString("O\t" + quote(path) + "\t" + hex.EncodeToString(sum[:]) + "\n")
	}
	for _, message := range saved.Messages {
		b.WriteString("M\t" + quote(message) + "\n")
	}
	for _, violation := range saved.Violations {
		b.WriteString("V\t" + quote(violation) + "\n")
	}
	b.WriteString("C\t" + strconv.Itoa(saved.Classes) + "\n")
	if saved.Ambiguous {
		b.WriteString("A\t\n")
	}
	b.WriteString("K\t" + saved.Key + "\n")
}
