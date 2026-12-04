package store

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// leaseRecord lists the package trees one project uses, so prune keeps them while the project exists.
// Mode is how the project got its files; leases written before Pico recorded it have none.
type leaseRecord struct {
	Project string    `json:"project"`
	Indexes []string  `json:"indexes"`
	Mode    Mode      `json:"mode,omitempty"`
	Updated time.Time `json:"updated"`
}

// Lease records the package trees a project uses, by index ID, and the mode that put them into the
// project, replacing its previous lease.
func (s *Store) Lease(project string, ids []string, mode Mode) error {
	absolute, err := filepath.Abs(project)
	if err != nil {
		return err
	}
	data, err := json.Marshal(leaseRecord{
		Project: absolute,
		Indexes: sortedUnique(append([]string(nil), ids...)),
		Mode:    mode,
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

// ProjectLease is one project's lease as the store holds it. Live is false once the project is gone.
type ProjectLease struct {
	Project string
	Indexes []string
	Mode    Mode
	Live    bool
}

// Leases reads every lease without changing any, skipping the ones a crash left damaged.
func (s *Store) Leases() ([]ProjectLease, error) {
	dir := filepath.Join(s.root, "leases")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var leases []ProjectLease
	for _, e := range entries {
		var lease leaseRecord
		ok, err := readRecord(filepath.Join(dir, e.Name()), &lease)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		_, statErr := os.Stat(lease.Project)
		leases = append(leases, ProjectLease{Project: lease.Project, Indexes: lease.Indexes, Mode: lease.Mode,
			Live: !errors.Is(statErr, fs.ErrNotExist)})
	}
	return leases, nil
}
