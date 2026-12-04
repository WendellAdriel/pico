package download

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/archive"
	"github.com/WendellAdriel/pico/internal/store"
)

// StoreKey is the download identity a store records a package tree under. It names the archive, not the
// files, so a hit is only trusted as far as its recorded provenance.
func (d *Downloader) StoreKey(dist Dist) string {
	return "dist " + dist.Type + " " + withoutCredentials(d.processURL(dist, dist.URL)) + " " + dist.Reference + " " + dist.Shasum
}

// tokenParams are the query parameters that carry credentials in dist URLs.
var tokenParams = []string{"access_token", "private_token", "token", "auth"}

// withoutCredentials drops a URL's userinfo and token parameters, so keys work across machines and never
// hold a secret. A URL without them comes back unchanged.
func withoutCredentials(rawURL string) string {
	if scheme, rest, ok := strings.Cut(rawURL, "://"); ok {
		end := strings.IndexAny(rest, "/?#")
		if end < 0 {
			end = len(rest)
		}
		if at := strings.LastIndex(rest[:end], "@"); at >= 0 {
			rawURL = scheme + "://" + rest[at+1:]
		}
	}
	base, query, ok := strings.Cut(rawURL, "?")
	if !ok {
		return rawURL
	}
	params := strings.Split(query, "&")
	params = slices.DeleteFunc(params, func(param string) bool {
		name, _, _ := strings.Cut(param, "=")
		if decoded, err := url.QueryUnescape(name); err == nil {
			name = decoded
		}
		return slices.Contains(tokenParams, strings.ToLower(strings.TrimSuffix(name, "[]")))
	})
	if len(params) == 0 {
		return base
	}
	return base + "?" + strings.Join(params, "&")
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
	if err != nil {
		return nil, false, err
	}
	entry, err := s.Import(root, expected)
	return entry, errors.As(err, &mismatch), err
}
