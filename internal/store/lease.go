package store

import (
	"encoding/json"
	"path/filepath"
	"time"
)

// leaseRecord lists the package trees one project uses, so prune keeps them while the project exists.
type leaseRecord struct {
	Project string    `json:"project"`
	Indexes []string  `json:"indexes"`
	Updated time.Time `json:"updated"`
}

// Lease records the package trees a project uses, by index ID, replacing its previous lease.
func (s *Store) Lease(project string, ids []string) error {
	absolute, err := filepath.Abs(project)
	if err != nil {
		return err
	}
	data, err := json.Marshal(leaseRecord{
		Project: absolute,
		Indexes: sortedUnique(append([]string(nil), ids...)),
		Updated: time.Now().UTC(),
	})
	if err != nil {
		return err
	}
	// Prune keeps whatever was used in the last week anyway, so a lease lost in a crash costs nothing and
	// is not worth an fsync after an install wrote thousands of files.
	return s.publishBytes(s.leasePath(absolute), data)
}

// LeasePath is the file holding a project's lease.
func (s *Store) LeasePath(project string) (string, error) {
	absolute, err := filepath.Abs(project)
	return s.leasePath(absolute), err
}

func (s *Store) leasePath(absolute string) string {
	return filepath.Join(s.root, "leases", hashName(absolute)+".json")
}
