package store

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Problem is something Verify found wrong: a package tree whose stored files no longer match it, a
// package index or key record a crash left damaged, or a key record that still holds credentials.
type Problem struct {
	// ID is the package index ID, empty for a key record.
	ID string
	// Path is the file inside the package tree, when one is at fault.
	Path   string
	Reason string
	// Record is the store file Repair removes for a damaged record or a key with credentials.
	Record string
	// Host names a key record's download host, without its credentials.
	Host string
}

func (p Problem) String() string {
	switch {
	case p.ID == "":
		return fmt.Sprintf("key %s: %s", p.Host, p.Reason)
	case p.Path != "":
		return fmt.Sprintf("%s: %s %s", p.ID, p.Path, p.Reason)
	}
	return fmt.Sprintf("%s: %s", p.ID, p.Reason)
}

// Verify rehashes every stored file and reports each package tree that uses a missing or changed one,
// each damaged record, and each key record that holds credentials. It changes nothing.
func (s *Store) Verify() ([]Problem, error) {
	checked := map[string]bool{}
	var problems []Problem
	err := s.walkPackages(func(_ string, entry *Entry, _ fs.FileInfo) error {
		problem, found, err := s.check(entry, checked)
		if found {
			problems = append(problems, problem)
		}
		return err
	}, func(path string) error {
		problems = append(problems, Problem{ID: idOfPackagePath(path), Reason: "the index is damaged", Record: path})
		return nil
	})
	if err != nil {
		return problems, err
	}
	err = s.walkKeyFiles(func(path string, record KeyRecord) error {
		if cleanKey(record.Key) != record.Key {
			problems = append(problems, Problem{Reason: "holds a credential", Record: path, Host: keyHost(record.Key)})
		}
		return nil
	}, func(path string) error {
		problems = append(problems, Problem{Reason: "the key record is damaged", Record: path, Host: filepath.Base(filepath.Dir(path)) + filepath.Base(path)[:6] + "…"})
		return nil
	})
	return problems, err
}

// idOfPackagePath turns a package index's file name back into its index ID.
func idOfPackagePath(path string) string {
	name := strings.TrimSuffix(filepath.Base(path), ".json")
	name, modes, hasModes := strings.Cut(name, ".")
	digest, err := hex.DecodeString(filepath.Base(filepath.Dir(path)) + name)
	if err != nil {
		return filepath.Base(path)
	}
	id := "sha256-" + base64.StdEncoding.EncodeToString(digest)
	if hasModes {
		id += "." + modes
	}
	return id
}

// check verifies one package tree; checked caches file results shared between trees.
func (s *Store) check(entry *Entry, checked map[string]bool) (Problem, bool, error) {
	if reason := invalidReason(entry); reason != "" {
		return Problem{ID: entry.ID(), Reason: reason}, true, nil
	}
	if entry.treeHash() != entry.Integrity {
		return Problem{ID: entry.ID(), Reason: "the file list does not match the integrity value"}, true, nil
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
			return Problem{ID: entry.ID(), Path: f.Path, Reason: "missing or changed"}, true, nil
		}
	}
	return Problem{}, false, nil
}

// Repair verifies the store under the exclusive lock, so no install changes it in between, and removes
// what it finds: package trees with their changed files, damaged records and key records with
// credentials. It returns the problems it removed. A later install downloads those packages again.
func (s *Store) Repair(ctx context.Context) ([]Problem, error) {
	unlock, err := s.Exclusive(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = unlock() }()
	problems, err := s.Verify()
	if err != nil {
		return nil, err
	}
	removed := map[string]bool{}
	for _, p := range problems {
		if p.Record != "" {
			if err := os.Remove(p.Record); err != nil && !os.IsNotExist(err) {
				return problems, err
			}
			continue
		}
		entry, ok, err := s.Entry(p.ID)
		if err == nil && ok {
			for _, f := range entry.Files {
				if f.Link == "" {
					if good, err := s.verifyFile(f.SHA256); err == nil && !good {
						_ = os.Remove(s.filePath(f.SHA256))
					}
				}
			}
		}
		path, err := s.packagePath(p.ID)
		if err != nil {
			return problems, err
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return problems, err
		}
		removed[p.ID] = true
	}
	return problems, s.removeKeys(func(r KeyRecord) bool { return removed[r.Index] })
}

func invalidReason(entry *Entry) string {
	if err := entry.validate(); err != nil {
		return err.Error()
	}
	return ""
}
