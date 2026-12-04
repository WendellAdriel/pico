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

// PruneReport counts what Prune removed and kept. Bytes is the disk space freed: a removed file that a
// project still links frees nothing.
type PruneReport struct {
	Packages int
	Files    int
	Bytes    int64
	Leases   int
	Kept     int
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

	var report PruneReport
	leased, err := s.liveLeases(&report.Leases)
	if err != nil {
		return PruneReport{}, err
	}
	used := map[string]bool{}
	removed := map[string]bool{}
	err = s.walkPackages(func(path string, entry *Entry, info fs.FileInfo) error {
		if leased[entry.ID()] || now.Sub(info.ModTime()) < keep {
			for _, f := range entry.Files {
				used[f.SHA256] = true
			}
			report.Kept++
			return nil
		}
		if err := os.Remove(path); err != nil {
			return err
		}
		removed[entry.ID()] = true
		report.Packages++
		return nil
	}, nil)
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
		if blocks, links := diskUse(info); links == 1 {
			report.Bytes += blocks
		}
		return os.Remove(path)
	})
	if err != nil {
		return report, err
	}
	return report, s.removeStaleTemp(now)
}

// liveLeases returns the trees named by leases whose project still exists, and drops the other leases,
// counting them in removed.
func (s *Store) liveLeases(removed *int) (map[string]bool, error) {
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
			*removed++
			continue
		}
		for _, id := range lease.Indexes {
			live[id] = true
		}
	}
	return live, nil
}

// walkPackages visits every package index. A record a crash left damaged goes to damaged, or is removed
// when damaged is nil.
func (s *Store) walkPackages(visit func(path string, entry *Entry, info fs.FileInfo) error, damaged func(path string) error) error {
	return walkRecords(filepath.Join(s.root, "packages"), func(path string, d fs.DirEntry) error {
		info, err := d.Info()
		if err != nil {
			return err
		}
		var entry Entry
		ok, err := readRecord(path, &entry)
		if err != nil || ok {
			if err != nil {
				return err
			}
			return visit(path, &entry, info)
		}
		if damaged != nil {
			return damaged(path)
		}
		return removeDamaged(path, nil)
	})
}

// walkRecords visits the regular files under dir. A dir that does not exist has none.
func walkRecords(dir string, visit func(path string, d fs.DirEntry) error) error {
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == dir && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		return visit(path, d)
	})
}

func (s *Store) walkFiles(visit func(path, sum string, info fs.FileInfo) error) error {
	return walkRecords(filepath.Join(s.root, "files"), func(path string, d fs.DirEntry) error {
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
	}, nil)
}

// walkKeyFiles visits every key record. A record a crash left damaged goes to damaged, or is removed when
// damaged is nil.
func (s *Store) walkKeyFiles(visit func(path string, record KeyRecord) error, damaged func(path string) error) error {
	return walkRecords(filepath.Join(s.root, "keys"), func(path string, _ fs.DirEntry) error {
		var record KeyRecord
		ok, err := readRecord(path, &record)
		if err != nil {
			return err
		}
		if ok {
			return visit(path, record)
		}
		if damaged != nil {
			return damaged(path)
		}
		return removeDamaged(path, nil)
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
