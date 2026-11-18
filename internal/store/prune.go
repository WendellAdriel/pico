package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// PruneReport counts what Prune removed.
type PruneReport struct {
	Packages int
	Files    int
	Bytes    int64
}

// staleTemp is how old a staging directory must be before prune treats it as left by a crash.
const staleTemp = time.Hour

// Prune removes package trees no live lease names and nobody used within keep, then the content files
// no remaining tree uses. It holds the exclusive store lock, so no install is adding content meanwhile.
func (s *Store) Prune(ctx context.Context, now time.Time, keep time.Duration) (PruneReport, error) {
	unlock, err := s.Exclusive(ctx)
	if err != nil {
		return PruneReport{}, err
	}
	defer func() { _ = unlock() }()

	leased, err := s.liveLeases()
	if err != nil {
		return PruneReport{}, err
	}
	var report PruneReport
	used := map[string]bool{}
	removed := map[string]bool{}
	err = s.walkPackages(func(path string, entry *Entry, info fs.FileInfo) error {
		if leased[entry.ID()] || now.Sub(info.ModTime()) < keep {
			for _, f := range entry.Files {
				used[f.SHA256] = true
			}
			return nil
		}
		if err := os.Remove(path); err != nil {
			return err
		}
		removed[entry.ID()] = true
		report.Packages++
		return nil
	})
	if err != nil {
		return report, err
	}
	if err := s.removeKeys(func(r KeyRecord) bool { return removed[r.Index] }); err != nil {
		return report, err
	}
	err = s.walkFiles(func(path, sum string, info fs.FileInfo) error {
		if used[sum] || now.Sub(published(info)) < staleTemp {
			return nil
		}
		report.Files++
		report.Bytes += info.Size()
		return os.Remove(path)
	})
	if err != nil {
		return report, err
	}
	return report, s.removeStaleTemp(now)
}

// liveLeases returns the trees named by leases whose project still exists, and drops the other leases.
func (s *Store) liveLeases() (map[string]bool, error) {
	live := map[string]bool{}
	dir := filepath.Join(s.root, "leases")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		var lease leaseRecord
		ok, err := readRecord(path, &lease)
		if err != nil {
			return nil, err
		}
		if !ok {
			// Without its lease, a project's trees are kept only while recently used, which Lease accepts.
			if err := removeDamaged(path, nil); err != nil {
				return nil, err
			}
			continue
		}
		if _, err := os.Stat(lease.Project); errors.Is(err, fs.ErrNotExist) {
			if err := os.Remove(path); err != nil {
				return nil, err
			}
			continue
		}
		for _, id := range lease.Indexes {
			live[id] = true
		}
	}
	return live, nil
}

func (s *Store) walkPackages(visit func(path string, entry *Entry, info fs.FileInfo) error) error {
	return filepath.WalkDir(filepath.Join(s.root, "packages"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		var entry Entry
		if ok, err := readRecord(path, &entry); err != nil || !ok {
			return removeDamaged(path, err)
		}
		return visit(path, &entry, info)
	})
}

func (s *Store) walkFiles(visit func(path, sum string, info fs.FileInfo) error) error {
	return filepath.WalkDir(filepath.Join(s.root, "files"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return visit(path, filepath.Base(filepath.Dir(path))+d.Name(), info)
	})
}

func (s *Store) removeKeys(drop func(KeyRecord) bool) error {
	return s.walkKeyFiles(func(path string, record KeyRecord) error {
		if drop(record) {
			return os.Remove(path)
		}
		return nil
	})
}

func (s *Store) walkKeyFiles(visit func(path string, record KeyRecord) error) error {
	return filepath.WalkDir(filepath.Join(s.root, "keys"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		var record KeyRecord
		if ok, err := readRecord(path, &record); err != nil || !ok {
			return removeDamaged(path, err)
		}
		return visit(path, record)
	})
}

// removeDamaged removes a record readRecord found damaged, or returns the error it hit instead.
func removeDamaged(path string, err error) error {
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Store) removeStaleTemp(now time.Time) error {
	dir := filepath.Join(s.root, "tmp")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			return err
		}
		if now.Sub(info.ModTime()) >= staleTemp {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	return s.removeOldFormats()
}

// removeOldFormats deletes the directories of earlier store formats, which nothing reads any more.
func (s *Store) removeOldFormats() error {
	entries, err := os.ReadDir(s.base)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() && e.Name() != FormatVersion && strings.HasPrefix(e.Name(), "v") && isDigits(e.Name()[1:]) {
			if err := os.RemoveAll(filepath.Join(s.base, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
