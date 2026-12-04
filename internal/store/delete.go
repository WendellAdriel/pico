package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
)

// InUseError means live projects lease a package tree that delete was asked to remove.
type InUseError struct {
	ID       string
	Projects []string
}

func (e *InUseError) Error() string {
	return fmt.Sprintf("%s is in use by %d projects", e.ID, len(e.Projects))
}

// ErrNoPackage means the store has no package tree with the ID delete was given.
var ErrNoPackage = errors.New("the store has no such package")

// Delete removes package trees and their key records under the exclusive lock. Unless force is set, it
// refuses, before removing anything, a tree a live project leases. Content files stay until prune, which
// removes those no remaining tree uses.
func (s *Store) Delete(ctx context.Context, ids []string, force bool) error {
	unlock, err := s.Exclusive(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = unlock() }()
	leases, err := s.Leases()
	if err != nil {
		return err
	}
	paths := make([]string, len(ids))
	for i, id := range ids {
		if paths[i], err = s.packagePath(id); err != nil {
			return err
		}
		if _, err := os.Stat(paths[i]); errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s: %w", id, ErrNoPackage)
		}
		var users []string
		for _, lease := range leases {
			if lease.Live && slices.Contains(lease.Indexes, id) {
				users = append(users, lease.Project)
			}
		}
		if len(users) > 0 && !force {
			slices.Sort(users)
			return &InUseError{ID: id, Projects: users}
		}
	}
	for _, path := range paths {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return s.removeKeys(func(r KeyRecord) bool { return slices.Contains(ids, r.Index) })
}
