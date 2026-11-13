package store

import (
	"path/filepath"
	"time"
)

// leaseRecord lists the package trees one project uses, so prune keeps them while the project exists.
type leaseRecord struct {
	Project     string    `json:"project"`
	Integrities []string  `json:"integrities"`
	Updated     time.Time `json:"updated"`
}

// Lease records the package trees a project uses, replacing its previous lease.
func (s *Store) Lease(project string, integrities []string) error {
	absolute, err := filepath.Abs(project)
	if err != nil {
		return err
	}
	return s.publishJSON(filepath.Join(s.root, "leases", hashName(absolute)+".json"), leaseRecord{
		Project:     absolute,
		Integrities: sortedUnique(append([]string(nil), integrities...)),
		Updated:     time.Now().UTC(),
	})
}
