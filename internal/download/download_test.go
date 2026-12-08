package download

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1" // #nosec G505 -- dist.shasum is SHA-1.
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WendellAdriel/pico/internal/archive"
	"github.com/WendellAdriel/pico/internal/cache"
	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/store"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

type recorder struct{ lines []string }

func (r *recorder) WriteErrorAt(_ ui.Verbosity, message string) { r.lines = append(r.lines, message) }

func (r *recorder) text() string { return strings.Join(r.lines, "\n") }

type testIO struct{ *recorder }

func (testIO) Interactive() bool { return false }
func (testIO) Ask(context.Context, ui.Question, string) (string, error) {
	return "", nil
}
func (testIO) Choose(context.Context, ui.Question, string) (string, error) { return "", nil }
func (testIO) AskSecret(context.Context, ui.Question) (string, error)      { return "", nil }
func (testIO) Confirm(context.Context, ui.Question, bool) (bool, error) {
	return false, nil
}

func zipBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	f, _ := w.Create("pkg/a.php")
	_, _ = f.Write([]byte("<?php"))
	_ = w.Close()
	return buf.Bytes()
}

func sha1Hex(b []byte) string {
	sum := sha1.Sum(b) // #nosec G401 -- dist.shasum is SHA-1.
	return hex.EncodeToString(sum[:])
}

type fixture struct {
	t       *testing.T
	out     *recorder
	http    *transport.Downloader
	cache   *cache.Cache
	d       *Downloader
	target  string
	headers []http.Header
}

func newFixture(t *testing.T, handler http.HandlerFunc) (*fixture, *httptest.Server) {
	t.Helper()
	f := &fixture{t: t, out: &recorder{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.headers = append(f.headers, r.Header.Clone())
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	io := testIO{f.out}
	config := composerconfig.New(func(string) (string, bool) { return "", false }, false, t.TempDir())
	http, err := transport.New(transport.Settings{MaxJobs: 4}, transport.NewAuth(config, io, nil), io, transport.NewProxies(func(string) string { return "" }))
	if err != nil {
		t.Fatal(err)
	}
	f.http = http
	f.cache = cache.New(f.out, t.TempDir(), cache.FilesAllowlist, false)
	f.d = &Downloader{HTTP: http, Cache: f.cache, Out: f.out, Sleep: func(time.Duration) {}}
	f.target = filepath.Join(t.TempDir(), "archive.zip")
	return f, server
}

func dist(url string) Dist {
	return Dist{Name: "acme/pkg", PrettyVersion: "1.0.0", Type: "zip", URL: url, URLs: []string{url}}
}

func TestDownloadStoresInTheFilesCache(t *testing.T) {
	body := zipBytes(t)
	var hits atomic.Int32
	f, server := newFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(body)
	})
	d := dist(server.URL + "/a.zip")
	d.Shasum = sha1Hex(body)
	if _, err := f.d.Download(context.Background(), d, f.target); err != nil {
		t.Fatal(err)
	}
	key := "acme/pkg/" + sha1Hex([]byte(d.URL)) + ".zip"
	if sum, ok := f.cache.SHA1(key); !ok || sum != d.Shasum {
		t.Fatalf("cache entry %s = %q, %v", key, sum, ok)
	}
	second := filepath.Join(t.TempDir(), "again.zip")
	if _, err := f.d.Download(context.Background(), d, second); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 {
		t.Fatalf("server hit %d times, want the second download from cache", hits.Load())
	}
	if !strings.Contains(f.out.text(), "  - Loading <info>acme/pkg</info> (<comment>1.0.0</comment>) from cache") {
		t.Fatalf("output = %q", f.out.text())
	}
}

func TestCachedFileWithAnotherShasumIsDownloadedAgain(t *testing.T) {
	body := zipBytes(t)
	var hits atomic.Int32
	f, server := newFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(body)
	})
	d := dist(server.URL + "/a.zip")
	stale := filepath.Join(t.TempDir(), "stale")
	if err := os.WriteFile(stale, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !f.cache.CopyFrom("acme/pkg/"+sha1Hex([]byte(d.URL))+".zip", stale) {
		t.Fatal("cache write failed")
	}
	d.Shasum = sha1Hex(body)
	if _, err := f.d.Download(context.Background(), d, f.target); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 {
		t.Fatal("the stale cache entry was used")
	}
}

func TestShasumMismatchFailsLikeComposer(t *testing.T) {
	f, server := newFixture(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(zipBytes(t)) })
	d := dist(server.URL + "/a.zip")
	d.Shasum = strings.Repeat("0", 40)
	_, err := f.d.Download(context.Background(), d, f.target)
	want := "The checksum verification of the file failed (downloaded from " + d.URL + ")"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
}

func TestTruncatedZipIsRetried(t *testing.T) {
	body := zipBytes(t)
	var hits atomic.Int32
	f, server := newFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) == 1 {
			_, _ = w.Write(body[:len(body)-30])
			return
		}
		_, _ = w.Write(body)
	})
	if _, err := f.d.Download(context.Background(), dist(server.URL+"/a.zip"), f.target); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 2 || !strings.Contains(f.out.text(), "zip end of central directory not found (file size: ") || !strings.Contains(f.out.text(), "bytes), retrying") {
		t.Fatalf("hits = %d, output = %q", hits.Load(), f.out.text())
	}
}

func TestClientErrorsAreNotRetriedButMirrorsAreTried(t *testing.T) {
	body := zipBytes(t)
	var broken atomic.Int32
	f, server := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/broken") {
			broken.Add(1)
			http.Error(w, "gone", http.StatusNotFound)
			return
		}
		_, _ = w.Write(body)
	})
	d := dist(server.URL + "/broken/a.zip")
	d.URLs = []string{d.URL, server.URL + "/mirror/a.zip"}
	if _, err := f.d.Download(context.Background(), d, f.target); err != nil {
		t.Fatal(err)
	}
	if broken.Load() != 1 {
		t.Fatalf("the 404 was requested %d times", broken.Load())
	}
	if !strings.Contains(f.out.text(), "    Failed downloading acme/pkg, trying the next URL (404: ") {
		t.Fatalf("output = %q", f.out.text())
	}
}

// The HTTP layer retries 5xx answers itself, so a broken archive shows FileDownloader's own three retries.
func TestBrokenDownloadsAreRetriedThreeTimes(t *testing.T) {
	var hits atomic.Int32
	f, server := newFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("not a zip"))
	})
	if _, err := f.d.Download(context.Background(), dist(server.URL+"/a.zip"), f.target); err == nil {
		t.Fatal("want an error")
	}
	if hits.Load() != 4 {
		t.Fatalf("hits = %d, want 1 + 3 retries", hits.Load())
	}
	if _, err := os.Stat(f.target); err == nil {
		t.Fatal("a failed download left its file")
	}
}

func TestRepositoryHeadersStayOnTheirOrigin(t *testing.T) {
	body := zipBytes(t)
	f, server := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/broken") {
			http.Error(w, "gone", http.StatusNotFound)
			return
		}
		_, _ = w.Write(body)
	})
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.headers = append(f.headers, r.Header.Clone())
		_, _ = w.Write(body)
	}))
	t.Cleanup(mirror.Close)
	d := dist(server.URL + "/broken/a.zip")
	d.URLs = []string{d.URL, mirror.URL + "/a.zip"}
	d.Options.Headers = []string{"X-Token: secret"}
	if _, err := f.d.Download(context.Background(), d, f.target); err != nil {
		t.Fatal(err)
	}
	if len(f.headers) != 2 || f.headers[0].Get("X-Token") != "secret" || f.headers[1].Get("X-Token") != "" {
		t.Fatalf("headers = %v", f.headers)
	}
}

func TestInstallSources(t *testing.T) {
	both := Candidate{Name: "acme/pkg", SourceType: "git", DistType: "zip"}
	dev := both
	dev.Dev = true
	cases := []struct {
		name      string
		pkg       Candidate
		prev      *Previous
		preferred any
		want      string
	}{
		{"stable defaults to dist", both, nil, "auto", "dist source"},
		{"dev defaults to source", dev, nil, "auto", "source dist"},
		{"prefer source", both, nil, "source", "source dist"},
		{"prefer dist", dev, nil, "dist", "dist source"},
		{"pattern", dev, nil, preferences("acme/*", "dist", "*", "source"), "dist source"},
		{"pattern auto keeps dev on source", dev, nil, preferences("ACME/*", "auto"), "source dist"},
		{"update keeps the previous source", both, &Previous{Source: "source"}, "auto", "source dist"},
		{"stable dist to dev takes the new default", dev, &Previous{Source: "dist"}, "auto", "source dist"},
		{"dist only", Candidate{Name: "acme/pkg", DistType: "zip"}, nil, "source", "dist"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := InstallSources(c.pkg, c.prev, c.preferred)
			if err != nil || strings.Join(got, " ") != c.want {
				t.Fatalf("sources = %v, %v, want %s", got, err, c.want)
			}
		})
	}
	if _, err := InstallSources(Candidate{Name: "acme/pkg", Version: "1.0.0.0"}, nil, "auto"); err == nil || err.Error() != "Package acme/pkg-1.0.0.0 must have a source or dist specified" {
		t.Fatalf("err = %v, want Composer's message", err)
	}
}

func TestFallbackOnlyGoesFromSourceToDist(t *testing.T) {
	out := &recorder{}
	var tried []string
	err := WithFallback([]string{"source", "dist"}, "acme/pkg", out, func(source string) error {
		tried = append(tried, source)
		if source == "source" {
			return &transport.TransportError{Message: "clone failed"}
		}
		return nil
	})
	if err != nil || strings.Join(tried, " ") != "source dist" {
		t.Fatalf("tried %v, %v", tried, err)
	}
	if !strings.Contains(out.text(), "    <warning>Failed to download acme/pkg from source: clone failed</warning>") || !strings.Contains(out.text(), "    <warning>Now trying to download from dist</warning>") {
		t.Fatalf("output = %q", out.text())
	}
	tried = nil
	err = WithFallback([]string{"dist", "source"}, "acme/pkg", &recorder{}, func(source string) error {
		tried = append(tried, source)
		return &transport.TransportError{Message: "broken"}
	})
	if err == nil || len(tried) != 1 {
		t.Fatalf("dist fell back to source: %v", tried)
	}
}

func preferences(pairs ...string) *phpjson.Array {
	rules := phpjson.NewObject()
	for i := 0; i+1 < len(pairs); i += 2 {
		rules.SetString(pairs[i], pairs[i+1])
	}
	return rules
}

func TestFetchImportsIntoTheStoreOnce(t *testing.T) {
	body := zipBytes(t)
	var hits atomic.Int32
	f, server := newFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(body)
	})
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := dist(server.URL + "/a.zip")
	d.Shasum = sha1Hex(body)
	entry, fetched, err := f.d.Fetch(context.Background(), s, d, "")
	if err != nil {
		t.Fatal(err)
	}
	if fetched.Provenance != store.ShasumVerified || fetched.FromStore || len(entry.Files) != 1 || entry.Files[0].Path != "a.php" {
		t.Fatalf("entry = %+v, fetched %+v", entry, fetched)
	}
	again, fetched, err := f.d.Fetch(context.Background(), s, d, entry.Integrity)
	if err != nil || again.Integrity != entry.Integrity || hits.Load() != 1 || !fetched.FromStore {
		t.Fatalf("second fetch: %v, hits %d, fetched %+v", err, hits.Load(), fetched)
	}
	// A store hit announces nothing, so it ends its turn at once and the next download need not wait.
	ended := false
	ctx := WithTurn(context.Background(), nil, func() { ended = true })
	if _, _, err := f.d.Fetch(ctx, s, d, entry.Integrity); err != nil || !ended {
		t.Fatalf("a store hit kept its turn: %v", err)
	}
	if _, _, err := f.d.Fetch(context.Background(), s, d, "sha256-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="); err == nil {
		t.Fatal("a lock integrity mismatch was accepted")
	}
	if _, ok := f.cache.SHA1(CacheKey("acme/pkg", d.URL, "zip")); ok {
		t.Fatal("the archive that failed the lock's integrity stayed in the files cache")
	}
}

func TestGarbageCollectionRunsOncePerProcess(t *testing.T) {
	out := &recorder{}
	files := cache.New(out, t.TempDir(), cache.FilesAllowlist, false)
	noEnv := func(string) (string, bool) { return "", false }
	gcCollected.Store(false)
	gcRoll = func() bool { return true }
	t.Cleanup(func() { gcRoll = rollGC; gcCollected.Store(false) })

	if CollectGarbage(files, out, time.Hour, 1<<20, func(string) (string, bool) { return "1", true }) {
		t.Fatal("collected under COMPOSER_TEST_SUITE")
	}
	if CollectGarbage(files, out, time.Hour, 1<<20, noEnv) {
		t.Fatal("collected a second time in one process")
	}
	gcCollected.Store(false)
	if !CollectGarbage(files, out, time.Hour, 1<<20, noEnv) {
		t.Fatal("did not collect on a winning roll")
	}
}

// Store keys and key records never hold credentials, so a store or its export can move between machines.
func TestStoreKeysLeaveCredentialsOut(t *testing.T) {
	plain := (&Downloader{}).StoreKey(Dist{Type: "zip", URL: "https://repo.example/a.zip?x=1", Reference: "abc", Shasum: "f00"})
	if plain != "dist zip https://repo.example/a.zip?x=1 abc f00" {
		t.Fatalf("a key without credentials changed: %q", plain)
	}
	for _, param := range []string{"access_token", "private_token", "token", "auth", "Access_Token", "access%5Ftoken", "access_token[]"} {
		key := (&Downloader{}).StoreKey(Dist{Type: "zip", URL: "https://user:s3cr3t@repo.example/a.zip?" + param + "=t0k3n&x=1", Reference: "abc", Shasum: "f00"})
		if key != plain {
			t.Errorf("%s: key %q, want %q", param, key, plain)
		}
	}

	body := zipBytes(t)
	f, server := newFixture(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
	root := t.TempDir()
	s, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	secret := strings.Replace(server.URL, "http://", "http://user:s3cr3t@", 1) + "/a.zip?access_token=t0k3n"
	if _, _, err := f.d.Fetch(context.Background(), s, dist(secret), ""); err != nil {
		t.Fatal(err)
	}
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path) // #nosec G304 G122 -- files of the test's own store.
		if bytes.Contains(data, []byte("s3cr3t")) || bytes.Contains(data, []byte("t0k3n")) {
			t.Errorf("%s holds a credential", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.d.Fetch(StoreOnly(context.Background()), s, dist(server.URL+"/a.zip"), ""); err != nil {
		t.Errorf("the same dist without credentials missed the store: %v", err)
	}
}

// A store entry an earlier Pico made from an archive whose only entry links to the package itself is
// refused like the archive, so a warm store doesn't install what a fresh one refuses (Composer a0cbd0659).
func TestStoreHitOfASymlinkedRootIsRefused(t *testing.T) {
	f, server := newFixture(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(zipBytes(t)) })
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tree := t.TempDir()
	if err := os.Symlink(".", filepath.Join(tree, "pkg")); err != nil {
		t.Fatal(err)
	}
	stored, err := s.Import(tree, "")
	if err != nil {
		t.Fatal(err)
	}
	d := dist(server.URL + "/a.zip")
	if err := s.Remember(f.d.StoreKey(d), stored.ID(), store.Computed); err != nil {
		t.Fatal(err)
	}
	_, _, err = f.d.Fetch(context.Background(), s, d, "")
	var refused *archive.SymlinkRootError
	if !errors.As(err, &refused) || refused.Name != "acme/pkg" {
		t.Fatalf("err = %v, want the symlinked root refused", err)
	}
}
