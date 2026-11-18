package classmap

import (
	"crypto/sha256"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sync"
)

// Parsed collects the classes of files parsed ahead of a scan, such as while a download is unpacked, by
// content hash. Its methods may be called from several goroutines.
type Parsed struct {
	mu    sync.Mutex
	table map[digest][]string
}

func NewParsed() *Parsed {
	return &Parsed{table: map[digest][]string{}}
}

// Wants reports whether a file with this path could be scanned: it has an extension Composer scans.
func (p *Parsed) Wants(rel string) bool {
	switch path.Ext(rel) {
	case ".php", ".inc", ".hh":
		return true
	}
	return false
}

// Inspect parses a file's content.
func (p *Parsed) Inspect(sha256Hex string, content []byte) {
	key, ok := parseDigest(sha256Hex)
	if !ok {
		return
	}
	p.inspect(key, content)
}

func (p *Parsed) inspect(key digest, content []byte) {
	classes := Classes(string(content))
	p.mu.Lock()
	p.table[key] = classes
	p.mu.Unlock()
}

// InspectFolders parses the scannable files under dirs, except under skip, such as the project's own
// folders while the install unpacks into vendor/.
func (p *Parsed) InspectFolders(dirs []string, skip string) {
	seen := map[string]bool{}
	var files []string
	for _, dir := range dirs {
		// The scan reads whatever this walk misses, so an error only ends the walk.
		_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case entry.IsDir() && path == skip:
				return filepath.SkipDir
			case entry.Type().IsRegular() && p.Wants(path) && !seen[path]:
				seen[path] = true
				files = append(files, path)
			}
			return nil
		})
	}
	runParallel(len(files), func(i int) {
		content, err := os.ReadFile(files[i]) // #nosec G304 -- a file under the root package's autoload folders.
		if err == nil {
			p.inspect(sha256.Sum256(content), content)
		}
	})
}

// Adopt adds classes parsed ahead of the scan, which the scan then finds without reading their files.
// Save adds the ones the scan used to the shared table. Call it before the scan starts.
func (c *Cache) Adopt(p *Parsed) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	c.ahead = p.table
}
