package store

import (
	"context"
	"fmt"
	"io/fs"
	"os"
)

// Problem is a package tree whose stored files no longer match it.
type Problem struct {
	Integrity string
	Path      string
	Reason    string
}

func (p Problem) String() string {
	return fmt.Sprintf("%s: %s (%s)", p.Integrity, p.Path, p.Reason)
}

// Verify rehashes every stored file and reports each package tree that uses a missing or changed one.
func (s *Store) Verify() ([]Problem, error) {
	checked := map[string]bool{}
	var problems []Problem
	err := s.walkPackages(func(_ string, entry *Entry, _ fs.FileInfo) error {
		problem, found, err := s.check(entry, checked)
		if found {
			problems = append(problems, problem)
		}
		return err
	})
	return problems, err
}

// check verifies one package tree; checked caches file results shared between trees.
func (s *Store) check(entry *Entry, checked map[string]bool) (Problem, bool, error) {
	if reason := invalidReason(entry); reason != "" {
		return Problem{Integrity: entry.Integrity, Reason: reason}, true, nil
	}
	if entry.treeHash() != entry.Integrity {
		return Problem{Integrity: entry.Integrity, Reason: "the file list does not match the integrity value"}, true, nil
	}
	for _, f := range entry.Files {
		if f.Link != "" {
			continue
		}
		ok, seen := checked[f.SHA256]
		if !seen {
			var err error
			if ok, err = s.verifyFile(f.SHA256); err != nil {
				return Problem{}, false, err
			}
			checked[f.SHA256] = ok
		}
		if !ok {
			return Problem{Integrity: entry.Integrity, Path: f.Path, Reason: "missing or changed"}, true, nil
		}
	}
	return Problem{}, false, nil
}

// Repair removes the package trees Verify reported and the changed files they used. A later install
// downloads them again.
func (s *Store) Repair(ctx context.Context, problems []Problem) (int, error) {
	unlock, err := s.Exclusive(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = unlock() }()
	removed := map[string]bool{}
	for _, p := range problems {
		entry, ok, err := s.Entry(p.Integrity)
		if err == nil && ok {
			for _, f := range entry.Files {
				if f.Link == "" {
					if good, err := s.verifyFile(f.SHA256); err == nil && !good {
						_ = os.Remove(s.filePath(f.SHA256))
					}
				}
			}
		}
		path, err := s.packagePath(p.Integrity)
		if err != nil {
			return len(removed), err
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return len(removed), err
		}
		removed[p.Integrity] = true
	}
	return len(removed), s.removeKeys(func(r KeyRecord) bool { return removed[r.Integrity] })
}

func invalidReason(entry *Entry) string {
	if err := entry.validate(); err != nil {
		return err.Error()
	}
	return ""
}
