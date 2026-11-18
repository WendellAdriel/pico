package classmap

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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

// HasResult reports whether the cache holds a previous dump's result, whose table knows the classes of
// the files that dump read.
func (c *Cache) HasResult() bool {
	return c != nil && c.saved != nil
}

// Begin marks the scan's start, from which timestamps are too recent to trust. A cache opened before
// the install wrote its files calls it once they are written, and before the scan records anything.
func (c *Cache) Begin() {
	if c != nil {
		c.facts = newFacts(time.Now())
	}
}

// Know records the content hash of a file this run wrote, so the scan finds its classes without reading
// it. Nothing may change the file between the write and the scan.
func (c *Cache) Know(path, sha256Hex string) {
	if sum, ok := parseDigest(sha256Hex); ok {
		c.sums[filepath.Clean(path)] = sum
	}
}

// Facts is the recorder for this run's scan, or nil without a cache.
func (c *Cache) Facts() *Facts {
	if c == nil {
		return nil
	}
	return c.facts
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
