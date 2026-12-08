package download

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/internal/archive"
	"github.com/WendellAdriel/pico/internal/store"
)

// StoreKey is the download identity a store records a package tree under. It names the archive, not the
// files, so a hit is only trusted as far as its recorded provenance.
func (d *Downloader) StoreKey(dist Dist) string {
	return "dist " + dist.Type + " " + store.WithoutCredentials(d.processURL(dist, dist.URL)) + " " + dist.Reference + " " + dist.Shasum
}

// Fetched is how Fetch got a package tree: the provenance recorded for it, and whether the store had it.
type Fetched struct {
	Provenance store.Provenance
	FromStore  bool
}

// ErrNotStored is Fetch's error under StoreOnly when the store doesn't hold the package.
var ErrNotStored = errors.New("the package is not in the store")

type storeOnlyKey struct{}

// StoreOnly makes Fetch return what the store holds and ErrNotStored instead of downloading.
func StoreOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, storeOnlyKey{}, true)
}

// Fetch makes sure the store holds the dist's package tree and returns it. expected is the lock's
// integrity value, or "" when the lock has none yet. One process at a time works on a given download.
// The caller holds the store's shared lock, so prune can't remove files before their index arrives.
func (d *Downloader) Fetch(ctx context.Context, s *store.Store, dist Dist, expected string) (*store.Entry, Fetched, error) {
	storeOnly, _ := ctx.Value(storeOnlyKey{}).(bool)
	key := d.StoreKey(dist)
	unlock, err := s.LockKey(ctx, key)
	if err != nil {
		return nil, Fetched{}, err
	}
	defer func() { _ = unlock() }()

	if record, ok, err := s.Resolve(key); err != nil {
		return nil, Fetched{}, err
	} else if ok && (expected == "" || store.IntegrityOf(record.Index) == expected) {
		if entry, found, err := s.Entry(record.Index); err != nil || found {
			// A store hit announces nothing: once its turn comes it ends it, so later downloads don't wait.
			turnTaken(ctx)()
			if found && symlinkedRoot(entry) {
				return nil, Fetched{}, symlinkRootError(dist)
			}
			return entry, Fetched{Provenance: record.Provenance, FromStore: found}, err
		}
	}

	if storeOnly {
		return nil, Fetched{}, ErrNotStored
	}
	staging, err := s.TempDir()
	if err != nil {
		return nil, Fetched{}, err
	}
	defer func() { _ = os.RemoveAll(staging) }()
	file := filepath.Join(staging, "archive."+dist.Type)
	cacheKey, err := d.Download(ctx, dist, file)
	if err != nil {
		return nil, Fetched{}, err
	}
	entry, corrupt, err := d.unpack(ctx, s, dist, file, expected)
	if err != nil {
		// A corrupt archive must not be served from the cache again (clearLastCacheWrite).
		if corrupt && d.Cache != nil && !d.Cache.ReadOnly() {
			d.Cache.Remove(cacheKey)
		}
		return nil, Fetched{}, err
	}
	provenance := store.Computed
	switch {
	case dist.Shasum != "":
		provenance = store.ShasumVerified
	case expected != "":
		provenance = store.LockVerified
	}
	if err := s.Remember(key, entry.ID(), provenance); err != nil {
		return nil, Fetched{}, err
	}
	return entry, Fetched{Provenance: provenance}, nil
}

// unpack adds the archive's package tree to the store. corrupt reports an archive that failed to extract
// or holds other files than expected.
func (d *Downloader) unpack(ctx context.Context, s *store.Store, dist Dist, file, expected string) (*store.Entry, bool, error) {
	var mismatch *store.IntegrityError
	request := archive.Request{Package: dist.Name, Type: dist.Type, File: file, Dir: filepath.Dir(file), DistURL: dist.URL, Limits: archive.DefaultLimits}
	builder := s.Builder()
	builder.Inspect = d.Inspect
	if streamed, err := archive.StreamZip(request, builder); err != nil {
		return nil, true, err
	} else if streamed {
		entry, err := builder.Finish(expected)
		return entry, errors.As(err, &mismatch), err
	}
	request.Dir = filepath.Join(request.Dir, "files")
	if err := os.Mkdir(request.Dir, 0o755); err != nil {
		return nil, false, err
	}
	if err := archive.Extract(ctx, request); err != nil {
		return nil, true, err
	}
	root, err := archive.ContentRoot(request.Dir)
	if _, ok := errors.AsType[*archive.SymlinkRootError](err); ok {
		return nil, false, symlinkRootError(dist)
	}
	if err != nil {
		return nil, false, err
	}
	entry, err := s.Import(root, expected)
	return entry, errors.As(err, &mismatch), err
}

// symlinkRootError is the dist's refusal for an archive whose only top-level entry is a symlink to a directory.
func symlinkRootError(dist Dist) error {
	unique := dist.Name
	if pkg, ok := dist.Package.(interface{ Version() string }); ok {
		unique += "-" + pkg.Version()
	}
	return &archive.SymlinkRootError{Package: unique, Name: dist.Name, PrettyVersion: dist.PrettyVersion}
}

// symlinkedRoot reports an entry an earlier Pico stored from such an archive: its only file is a top-level
// link to the package itself, so the store must not serve it where the archive is now refused.
func symlinkedRoot(e *store.Entry) bool {
	if len(e.Files) != 1 || len(e.Dirs) != 0 {
		return false
	}
	f := e.Files[0]
	return f.Link != "" && !strings.Contains(f.Path, "/") && path.Join(".", f.Link) == "."
}
