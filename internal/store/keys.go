package store

import (
	"fmt"
	"path/filepath"
	"time"
)

// Provenance says how far Pico trusts that a package tree belongs to the download it was keyed by.
type Provenance string

const (
	// Computed means Pico only hashed what it downloaded; nothing vouched for the bytes.
	Computed Provenance = "computed"
	// ShasumVerified means the archive matched the repository's dist.shasum.
	ShasumVerified Provenance = "shasum-verified"
	// LockVerified means the tree matched an integrity value in pico.lock.
	LockVerified Provenance = "lock-integrity-verified"
)

func (p Provenance) rank() int {
	switch p {
	case ShasumVerified, LockVerified:
		return 1
	}
	return 0
}

func (p Provenance) known() bool { return p == Computed || p == ShasumVerified || p == LockVerified }

// KeyRecord ties a package's download identity to the tree it produced.
type KeyRecord struct {
	Key        string     `json:"key"`
	Integrity  string     `json:"integrity"`
	Provenance Provenance `json:"provenance"`
	Recorded   time.Time  `json:"recorded"`
}

func (s *Store) keyPath(key string) string {
	name := hashName(key)
	return filepath.Join(s.root, "keys", name[:2], name[2:]+".json")
}

// Remember records that key produced the tree with this integrity. A verified record is never replaced
// by a weaker one for the same tree.
func (s *Store) Remember(key, integrity string, provenance Provenance) error {
	if _, err := digestHex(integrity); err != nil {
		return err
	}
	current, ok, err := s.Resolve(key)
	if err != nil {
		return err
	}
	if ok && current.Integrity == integrity && current.Provenance.rank() >= provenance.rank() {
		return nil
	}
	return s.publishJSON(s.keyPath(key), KeyRecord{Key: key, Integrity: integrity, Provenance: provenance, Recorded: time.Now().UTC()})
}

// Resolve returns the record for key, if one exists.
func (s *Store) Resolve(key string) (KeyRecord, bool, error) {
	var record KeyRecord
	ok, err := readJSON(s.keyPath(key), &record)
	if err != nil || !ok {
		return KeyRecord{}, false, err
	}
	if record.Key != key {
		return KeyRecord{}, false, fmt.Errorf("%s: the record names another key", s.keyPath(key))
	}
	return record, true, nil
}
