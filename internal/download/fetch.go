package download

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/WendellAdriel/pico/internal/archive"
	"github.com/WendellAdriel/pico/internal/store"
)

// StoreKey is the download identity a store records a package tree under. It names the archive, not the
// files, so a hit is only trusted as far as its recorded provenance.
func (d *Downloader) StoreKey(dist Dist) string {
	return "dist " + dist.Type + " " + d.processURL(dist, dist.URL) + " " + dist.Reference + " " + dist.Shasum
}

// Fetch makes sure the store holds the dist's package tree and returns it. expected is the lock's
// integrity value, or "" when the lock has none yet. One process at a time works on a given download.
// The caller holds the store's shared lock, so prune can't remove files before their index arrives.
func (d *Downloader) Fetch(ctx context.Context, s *store.Store, dist Dist, expected string) (*store.Entry, store.Provenance, error) {
	key := d.StoreKey(dist)
	unlock, err := s.LockKey(ctx, key)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = unlock() }()

	if record, ok, err := s.Resolve(key); err != nil {
		return nil, "", err
	} else if ok && (expected == "" || store.IntegrityOf(record.Index) == expected) {
		if entry, found, err := s.Entry(record.Index); err != nil || found {
			return entry, record.Provenance, err
		}
	}

	staging, err := s.TempDir()
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = os.RemoveAll(staging) }()
	file := filepath.Join(staging, "archive."+dist.Type)
	cacheKey, err := d.Download(ctx, dist, file)
	if err != nil {
		return nil, "", err
	}
	extracted := filepath.Join(staging, "files")
	if err := os.Mkdir(extracted, 0o755); err != nil {
		return nil, "", err
	}
	request := archive.Request{Package: dist.Name, Type: dist.Type, File: file, Dir: extracted, DistURL: dist.URL, Limits: archive.DefaultLimits}
	if err := archive.Extract(ctx, request); err != nil {
		// A corrupt archive must not be served from the cache again (clearLastCacheWrite).
		if d.Cache != nil && !d.Cache.ReadOnly() {
			d.Cache.Remove(cacheKey)
		}
		return nil, "", err
	}
	root, err := archive.ContentRoot(extracted)
	if err != nil {
		return nil, "", err
	}
	entry, err := s.Import(root, expected)
	if err != nil {
		var mismatch *store.IntegrityError
		if errors.As(err, &mismatch) && d.Cache != nil && !d.Cache.ReadOnly() {
			d.Cache.Remove(cacheKey)
		}
		return nil, "", err
	}
	provenance := store.Computed
	switch {
	case dist.Shasum != "":
		provenance = store.ShasumVerified
	case expected != "":
		provenance = store.LockVerified
	}
	if err := s.Remember(key, entry.ID(), provenance); err != nil {
		return nil, "", err
	}
	return entry, provenance, nil
}
