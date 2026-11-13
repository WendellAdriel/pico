package store

import (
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
	return s.publishJSON(filepath.Join(s.root, "leases", hashName(absolute)+".json"), leaseRecord{
		Project: absolute,
		Indexes: sortedUnique(append([]string(nil), ids...)),
		Updated: time.Now().UTC(),
	})
}
