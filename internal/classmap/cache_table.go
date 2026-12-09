package classmap

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/internal/filesig"
	"github.com/WendellAdriel/pico/internal/fsutil"
)

// Know records the content hash of a file this run wrote, so the scan finds its classes without reading
// it. Nothing may change the file between the write and the scan.
func (c *Cache) Know(path, sha256Hex string) {
	if sum, ok := parseDigest(sha256Hex); ok {
		c.sums[filepath.Clean(path)] = sum
	}
}

func (c *Cache) findClasses(path string) ([]string, error) {
	if sum, written := c.sums[filepath.Clean(path)]; written {
		c.facts.content(path, fileContent(sum))
		if classes, ok := c.lookup(sum); ok {
			// Its stat state lets the next run check the file without reading it.
			_, _ = c.facts.stat(path)
			c.mu.Lock()
			c.used[sum] = classes
			c.mu.Unlock()
			return classes, nil
		}
	}
	info, err := c.facts.stat(path)
	if err != nil {
		return FindClasses(path)
	}
	c.loadTable()
	sig := filesig.Of(info)
	state := fileState{sig: sig.String()}
	trusted := !c.facts.isRecent(sig.Mtime) && !c.facts.isRecent(sig.Ctime)
	c.mu.Lock()
	previous, ok := c.files[path]
	ok = ok && trusted && previous.sig == state.sig
	var classes []string
	if ok {
		classes, ok = c.classesOf(previous.sum)
	}
	c.mu.Unlock()
	if ok {
		state.sum = previous.sum
		c.facts.content(path, fileContent(state.sum))
		c.remember(path, state, classes, trusted)
		return classes, nil
	}
	data, err := os.ReadFile(path) // #nosec G304 -- a file the autoload configuration names.
	if err != nil {
		return FindClasses(path)
	}
	state.sum = sha256.Sum256(data)
	c.facts.content(path, fileContent(state.sum))
	c.mu.Lock()
	c.reads++
	classes, ok = c.classesOf(state.sum)
	c.mu.Unlock()
	if !ok {
		classes = Classes(string(data))
		c.mu.Lock()
		c.parsed[state.sum] = classes
		c.mu.Unlock()
	}
	c.remember(path, state, classes, trusted)
	return classes, nil
}

// lookup finds a content hash in the saved and shared tables, which no longer change once loaded, so
// it needs no lock.
func (c *Cache) lookup(key digest) ([]string, bool) {
	c.loadTable()
	if classes, ok := c.known[key]; ok {
		return classes, true
	}
	c.loadShared.Do(func() { c.shared = readTable(c.sharedPath) })
	if classes, ok := c.shared[key]; ok {
		return classes, true
	}
	classes, ok := c.ahead[key]
	return classes, ok
}

// classesOf looks a content hash up; the caller holds mu.
func (c *Cache) classesOf(key digest) ([]string, bool) {
	if classes, ok := c.used[key]; ok {
		return classes, true
	}
	if classes, ok := c.known[key]; ok {
		return classes, true
	}
	c.loadShared.Do(func() { c.shared = readTable(c.sharedPath) })
	if classes, ok := c.shared[key]; ok {
		return classes, true
	}
	classes, ok := c.ahead[key]
	return classes, ok
}

// readTable reads a shared class table. A missing or outdated one is empty.
func readTable(path string) map[digest][]string {
	table := map[digest][]string{}
	if path == "" {
		return table
	}
	data, err := os.ReadFile(path) // #nosec G304 -- Pico's own cache file.
	if err != nil || !bytes.HasPrefix(data, []byte(cacheHeader)) {
		return table
	}
	for line := range strings.SplitSeq(string(data[len(cacheHeader):]), "\n") {
		if rest, ok := strings.CutPrefix(line, "C\t"); ok {
			fields := strings.Split(rest, "\t")
			if key, ok := parseDigest(fields[0]); ok {
				table[key] = fields[1:]
			}
		}
	}
	return table
}

// saveShared adds the classes this run parsed to the shared table. Two projects saving at once can each
// drop the other's additions, which only costs a later parse.
func (c *Cache) saveShared() error {
	if c.sharedPath == "" {
		return nil
	}
	c.loadShared.Do(func() { c.shared = readTable(c.sharedPath) })
	for key, classes := range c.ahead {
		if _, used := c.used[key]; used {
			if _, ok := c.shared[key]; !ok {
				c.parsed[key] = classes
			}
		}
	}
	if len(c.parsed) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString(cacheHeader)
	writeClasses(&b, c.shared)
	writeClasses(&b, c.parsed)
	if err := os.MkdirAll(filepath.Dir(c.sharedPath), 0o777); err != nil { // #nosec G301 -- the umask applies.
		return err
	}
	return fsutil.SafeFilePutContents(c.sharedPath, []byte(b.String()), 0o666)
}

func writeClasses(b *strings.Builder, table map[digest][]string) {
	for key, classes := range table {
		b.WriteString("C\t")
		writeHex(b, key)
		for _, class := range classes {
			b.WriteByte('\t')
			b.WriteString(class)
		}
		b.WriteByte('\n')
	}
}

// writeTable writes the class table and the files whose state the next scan can trust.
func writeTable(b *strings.Builder, classes map[digest][]string, files map[string]fileState) {
	writeClasses(b, classes)
	for path, state := range files {
		b.WriteString("F\t")
		b.WriteString(quote(path))
		b.WriteByte('\t')
		b.WriteString(state.sig)
		b.WriteByte('\t')
		writeHex(b, state.sum)
		b.WriteByte('\n')
	}
}

func writeHex(b *strings.Builder, sum digest) {
	var buf [2 * sha256.Size]byte
	hex.Encode(buf[:], sum[:])
	b.Write(buf[:])
}

// remember keeps a file's classes, and its state for the next run when its timestamps can be trusted.
func (c *Cache) remember(path string, state fileState, classes []string, trusted bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.used[state.sum] = classes
	if trusted {
		c.read[path] = state
	}
}
