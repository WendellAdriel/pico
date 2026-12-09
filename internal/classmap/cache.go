package classmap

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/WendellAdriel/pico/internal/filesig"
	"github.com/WendellAdriel/pico/internal/fsutil"
)

// cacheHeader starts the cache file. Its version changes whenever the parser could find different classes
// in the same source, or the format changes.
const cacheHeader = "pico-autoload 4\n"

// tableStart ends the result section. The class table after it is only parsed when a scan runs.
const tableStart = "--\n"

type digest = [sha256.Size]byte

// Cache keeps what the last autoload dump learned: the dump's result with the filesystem facts it
// depended on, so a dump with the same inputs can skip the scan entirely, and the classes of each file it
// read, by content hash, with the file's state, so an unchanged file is neither read nor parsed again.
//
// Each line starts with a tag and holds tab-separated fields. Class names can hold any byte but tabs and
// newlines, and other text is quoted when it holds either.
type Cache struct {
	mu   sync.Mutex
	path string
	// saved is the previous dump's result and the facts it depended on.
	saved *savedResult
	// tableAt is where the class table starts in the file opened, whose state is tableSig, or -1 without
	// a table. load reads it into known and files.
	tableAt  int64
	tableSig filesig.Sig
	load     sync.Once
	// known holds the classes of each content hash, and files each file's state and content hash, as saved.
	known map[digest][]string
	files map[string]fileState
	// facts records this run's scan, read the files it read and used their classes.
	facts  *Facts
	read   map[string]fileState
	used   map[digest][]string
	result *Result
	reused bool
	// resave rewrites the reused result with the new states of paths that kept their content.
	resave bool
	// reads counts the files this run read.
	reads int
	// sums are the content hashes of files this run wrote, which need no reading.
	sums map[string]digest
	// shared is the class table every project shares, loaded on first use, and parsed the classes
	// this run found in no table.
	sharedPath string
	shared     map[digest][]string
	loadShared sync.Once
	parsed     map[digest][]string
	// ahead holds classes parsed before the scan (Adopt). It does not change during the scan.
	ahead map[digest][]string
}

type fileState struct {
	sig string
	sum digest
}

// OpenCache loads the cache at path. A missing, unreadable or outdated cache starts empty.
func OpenCache(path string) *Cache {
	c := &Cache{path: path, tableAt: -1, known: map[digest][]string{}, files: map[string]fileState{}, read: map[string]fileState{},
		used: map[digest][]string{}, facts: newFacts(time.Now()), sums: map[string]digest{}, shared: map[digest][]string{},
		parsed: map[digest][]string{}}
	head, err := c.readHead(path)
	if err != nil || !bytes.HasPrefix(head, []byte(cacheHeader)) {
		c.tableAt = -1
		return c
	}
	head = head[len(cacheHeader):]
	saved := &savedResult{Result: &Result{Outputs: map[string]digest{}}, reals: map[string]realFact{}, globs: map[string][]string{}}
	// Copying the head into a string took 3 ms on a 10 MB cache; nothing writes to head after this.
	for line := range strings.SplitSeq(unsafe.String(unsafe.SliceData(head), len(head)), "\n") { // #nosec G103 -- see above.
		tag, rest, _ := strings.Cut(line, "\t")
		switch tag {
		case "P":
			if fields := strings.Split(rest, "\t"); len(fields) == 3 {
				saved.facts = append(saved.facts, savedFact{unquote(fields[0]), fields[1], fields[2]})
			}
		case "R":
			if fields := strings.Split(rest, "\t"); len(fields) == 3 {
				saved.reals[unquote(fields[0])] = realFact{unquote(fields[1]), fields[2] == "1"}
			}
		case "G":
			fields := strings.Split(rest, "\t")
			matches := []string{}
			for _, match := range fields[1:] {
				matches = append(matches, unquote(match))
			}
			saved.globs[unquote(fields[0])] = matches
		case "O":
			if path, sum, ok := strings.Cut(rest, "\t"); ok {
				if key, ok := parseDigest(sum); ok {
					saved.Outputs[unquote(path)] = key
				}
			}
		case "M":
			saved.Messages = append(saved.Messages, unquote(rest))
		case "V":
			saved.Violations = append(saved.Violations, unquote(rest))
		case "C":
			saved.Classes, _ = strconv.Atoi(rest)
		case "A":
			saved.Ambiguous = true
		case "K":
			saved.Key = rest
		}
	}
	if saved.Key != "" {
		c.saved = saved
	}
	return c
}

// loadTable parses the class table on first use.
func (c *Cache) loadTable() {
	c.load.Do(func() {
		table := c.openedTable()
		for line := range strings.SplitSeq(string(table), "\n") {
			tag, rest, _ := strings.Cut(line, "\t")
			fields := strings.Split(rest, "\t")
			switch tag {
			case "C":
				if key, ok := parseDigest(fields[0]); ok {
					c.known[key] = fields[1:]
				}
			case "F":
				if key, ok := parseDigest(fields[len(fields)-1]); ok && len(fields) == 3 {
					c.files[unquote(fields[0])] = fileState{fields[1], key}
				}
			}
		}
	})
}

// readHead reads the file up to the class table, which can be as large again, and notes where the
// table starts.
func (c *Cache) readHead(path string) ([]byte, error) {
	f, err := os.Open(path) // #nosec G304 -- Pico's own cache file.
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	c.tableSig = filesig.Of(info)
	marker := []byte("\n" + tableStart)
	// Sized for the whole file, of which only the pages read are touched.
	data := make([]byte, 0, info.Size()+1)
	const chunk = 1 << 20
	for {
		from := max(0, len(data)-len(marker)+1)
		n, err := f.Read(data[len(data):min(cap(data), len(data)+chunk)])
		data = data[:len(data)+n]
		if i := bytes.Index(data[from:], marker); i >= 0 {
			end := from + i + 1
			c.tableAt = int64(end + len(tableStart))
			return data[:end], nil
		}
		if err == io.EOF {
			return data, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// openedTable reads the class table from the file OpenCache read, or nothing once another run replaced it.
func (c *Cache) openedTable() []byte {
	if c.tableAt < 0 {
		return nil
	}
	f, err := os.Open(c.path)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil || filesig.Of(info) != c.tableSig {
		return nil
	}
	table, err := io.ReadAll(io.NewSectionReader(f, c.tableAt, 1<<62))
	if err != nil {
		return nil
	}
	return table
}

// Share adds the class table at path, which other projects read and extend too. A file whose contents
// any project parsed before is not parsed again.
func (c *Cache) Share(path string) {
	c.sharedPath = path
	// Reading the table takes a few milliseconds, which the scan's start can hide.
	go c.loadShared.Do(func() { c.shared = readTable(path) })
}

// Begin marks the scan's start, from which timestamps are too recent to trust. A cache opened before
// the install wrote its files calls it once they are written, and before the scan records anything.
func (c *Cache) Begin() {
	if c != nil {
		c.facts = newFacts(time.Now())
	}
}

// Facts is the recorder for this run's scan, or nil without a cache.
func (c *Cache) Facts() *Facts {
	if c == nil {
		return nil
	}
	return c.facts
}

// Save writes what this run learned, unless it reused the saved result. The result is left out when a
// fact it depends on changed too recently for its timestamps to show another change.
func (c *Cache) Save() (err error) {
	if c.reused && !c.resave {
		return nil
	}
	shared := make(chan error, 1)
	go func() { shared <- c.saveShared() }()
	defer func() {
		if sharedErr := <-shared; err == nil {
			err = sharedErr
		}
	}()
	var b strings.Builder
	b.WriteString(cacheHeader)
	switch {
	case c.reused:
		c.loadTable()
		c.writeSaved(&b, c.saved)
		b.WriteString(tableStart)
		writeTable(&b, c.known, c.files)
	default:
		// The class table does not depend on the result, so it is built alongside it.
		table := make(chan string, 1)
		go func() {
			var t strings.Builder
			writeTable(&t, c.used, c.read)
			table <- t.String()
		}()
		if saved := c.recorded(); c.result != nil && c.result.Key != "" && saved != nil {
			kept := make(chan error, 1)
			go func() { kept <- c.keepOutputs() }()
			defer func() {
				if keepErr := <-kept; err == nil {
					err = keepErr
				}
			}()
			c.writeSaved(&b, saved)
		}
		b.WriteString(tableStart)
		b.WriteString(<-table)
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o777); err != nil { // #nosec G301 -- the umask applies.
		return err
	}
	return fsutil.SafeFilePutContents(c.path, []byte(b.String()), 0o666)
}

func parseDigest(text string) (digest, bool) {
	var key digest
	n, err := hex.Decode(key[:], []byte(text))
	return key, err == nil && n == len(key)
}

// quote leaves plain text as it is, so the common case costs nothing to read back.
func quote(text string) string {
	if strings.ContainsAny(text, "\t\n\r\\") || strings.HasPrefix(text, `"`) {
		return strconv.Quote(text)
	}
	return text
}

func unquote(text string) string {
	if !strings.HasPrefix(text, `"`) {
		return text
	}
	if unquoted, err := strconv.Unquote(text); err == nil {
		return unquoted
	}
	return text
}
