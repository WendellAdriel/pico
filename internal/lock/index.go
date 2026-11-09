package lock

import (
	"strings"
)

// Index is Pico's machine-local state for one project, kept next to vendor/ and never committed. It says
// which store entry holds each locked package, and it can always be rebuilt from pico.lock and the store.
type Index struct {
	Format   int     `json:"format"`
	Lock     string  `json:"lock"` // digest of pico.lock as read, to notice any change to it
	Packages []Entry `json:"packages"`
}

// Entry is one locked package in the index.
type Entry struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Dev     bool   `json:"dev,omitempty"`
	// Key names where the files come from, using only what the lock records: the dist type, URL and
	// reference, or the relative path of a path package. It is the same on every machine.
	Key string `json:"key"`
	// Integrity is the tree hash pico.lock expects for the package's files, empty until Pico first stores it.
	Integrity string `json:"integrity,omitempty"`
	// Content is the tree hash of the files the store holds under Key, empty when the store lacks them.
	// It is always empty for path packages, which are linked instead of stored.
	Content string `json:"content,omitempty"`
}

// BuildIndex derives the index from pico.lock alone, then fills in contents the store already knows.
// It never resolves: every entry is a locked package, exactly as locked.
func BuildIndex(lockData []byte, stored map[string]string) (Index, error) {
	lock, err := ParsePicoLock(lockData)
	if err != nil {
		return Index{}, err
	}
	index := Index{Format: 1, Lock: Digest(lockData)}
	for _, locked := range lock.Packages {
		p := locked.Package()
		entry := Entry{Name: p.Name, Version: p.Version, Dev: p.Dev, Key: storeKey(p), Integrity: locked.Integrity}
		if p.Dist.Type != "path" {
			entry.Content = stored[entry.Key]
		}
		index.Packages = append(index.Packages, entry)
	}
	return index, nil
}

func storeKey(p Package) string {
	switch {
	case p.Dist.Type == "path":
		return "path:" + p.Dist.URL
	case p.Dist.URL != "":
		return "dist:" + p.Dist.Type + ":" + p.Dist.URL + "#" + p.Dist.Reference
	default:
		return "source:" + p.Source.Type + ":" + p.Source.URL + "#" + p.Source.Reference
	}
}

// Fresh reports whether the index still describes this pico.lock.
func (ix Index) Fresh(lockData []byte) bool { return ix.Lock == Digest(lockData) }

// Missing lists packages whose files are not in the store yet, so an offline install cannot proceed.
// With production set, dev packages are left out, as for install --no-dev.
func (ix Index) Missing(production bool) []Entry {
	var missing []Entry
	for _, e := range ix.Packages {
		if e.Content == "" && (!production || !e.Dev) && !strings.HasPrefix(e.Key, "path:") {
			missing = append(missing, e)
		}
	}
	return missing
}
