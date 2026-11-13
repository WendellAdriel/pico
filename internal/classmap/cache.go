package classmap

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/WendellAdriel/pico/internal/fsutil"
)

// cacheHeader starts the cache file. Its version changes whenever the parser could find different classes
// in the same source.
const cacheHeader = "pico-classmap 1\n"

type digest = [sha256.Size]byte

// Cache remembers the classes each file declares, keyed by the SHA-256 of its contents, so unchanged
// files skip the parser on the next scan. Class names can hold any byte but tabs and newlines, so each
// line is a hex digest followed by its classes, all separated by tabs.
type Cache struct {
	mu      sync.Mutex
	path    string
	known   map[digest][]string
	used    map[digest][]string
	changed bool
}

// OpenCache loads the cache at path. A missing, unreadable or outdated cache starts empty.
func OpenCache(path string) *Cache {
	c := &Cache{path: path, known: map[digest][]string{}, used: map[digest][]string{}}
	data, err := os.ReadFile(path) // #nosec G304 -- Pico's own cache file.
	if err != nil || !bytes.HasPrefix(data, []byte(cacheHeader)) {
		return c
	}
	for line := range strings.SplitSeq(string(data[len(cacheHeader):]), "\n") {
		fields := strings.Split(line, "\t")
		var key digest
		if n, err := hex.Decode(key[:], []byte(fields[0])); err != nil || n != len(key) {
			continue
		}
		c.known[key] = fields[1:]
	}
	return c
}

func (c *Cache) findClasses(path string) ([]string, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- a file the autoload configuration names.
	if err != nil {
		return FindClasses(path)
	}
	key := sha256.Sum256(data)
	c.mu.Lock()
	classes, ok := c.used[key]
	if !ok {
		classes, ok = c.known[key]
	}
	c.mu.Unlock()
	if !ok {
		classes = Classes(string(data))
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, seen := c.known[key]; !seen {
		c.changed = true
	}
	c.used[key] = classes
	return classes, nil
}

// Save writes the entries this run used, dropping the others, when they differ from what was loaded.
func (c *Cache) Save() error {
	if !c.changed && len(c.used) == len(c.known) {
		return nil
	}
	var b strings.Builder
	b.WriteString(cacheHeader)
	for key, classes := range c.used {
		b.WriteString(hex.EncodeToString(key[:]))
		for _, class := range classes {
			b.WriteString("\t" + class)
		}
		b.WriteByte('\n')
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o777); err != nil { // #nosec G301 -- the umask applies.
		return err
	}
	return fsutil.SafeFilePutContents(c.path, []byte(b.String()), 0o666)
}
