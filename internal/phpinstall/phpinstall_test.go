package phpinstall

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// fakeIndex serves the recorded StaticPHP index from testdata. Each set's version file for the test
// platform points at a small tar.gz holding a fake php, unless a test overrides the artifact.
type fakeIndex struct {
	t        *testing.T
	server   *httptest.Server
	mu       sync.Mutex
	archives map[string][]byte // by file name
	patch    map[string]string // set/minor -> php-version override
	badSum   bool
	requests map[string]int
}

func newFakeIndex(t *testing.T) *fakeIndex {
	f := &fakeIndex{t: t, archives: map[string][]byte{}, patch: map[string]string{}, requests: map[string]int{}}
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeIndex) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests[r.URL.Path]++
	set, name, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if archive, ok := f.archives[name]; ok {
		_, _ = w.Write(archive)
		return
	}
	data, err := os.ReadFile(filepath.Join("testdata", "index", set, name)) // #nosec G703 -- the recorded index in testdata.
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if !strings.HasPrefix(name, "version_") {
		var versions map[string]any
		if err := json.Unmarshal(data, &versions); err != nil {
			f.t.Fatal(err)
		}
		latest := versions["latest"].(map[string]any)
		for line := range latest {
			if patch, ok := f.patch[set+"/"+line]; ok {
				latest[line] = patch
			}
		}
		data, _ = json.Marshal(versions)
		_, _ = w.Write(data)
		return
	}
	var version map[string]any
	if err := json.Unmarshal(data, &version); err != nil {
		f.t.Fatal(err)
	}
	minor := version["minor"].(string)
	patch := version["php-version"].(string)
	if override, ok := f.patch[set+"/"+minor]; ok {
		patch = override
		version["php-version"] = patch
	}
	artifacts := version["artifacts"].(map[string]any)
	if _, ok := artifacts[testPlatform]; ok {
		file := "php-" + patch + "-cli-" + testPlatform + ".tar.gz"
		archive := phpArchive(f.t, set+" "+patch)
		f.archives[file] = archive
		sum := sha256.Sum256(archive)
		if f.badSum {
			sum[0] ^= 0xff
		}
		artifacts[testPlatform].(map[string]any)["cli"] = map[string]any{"file": file, "size": len(archive), "sha256": hex.EncodeToString(sum[:])}
	}
	data, _ = json.Marshal(version)
	_, _ = w.Write(data)
}

func (f *fakeIndex) downloads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for path, count := range f.requests {
		if strings.HasSuffix(path, ".tar.gz") {
			n += count
		}
	}
	return n
}

// testPlatform is linux-x86_64 so the recorded index has builds of every set for it.
const testPlatform = "linux-x86_64"

// phpArchive is a tar.gz holding one executable php file whose content names the build.
func phpArchive(t *testing.T, content string) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := "#!/bin/sh\necho '" + content + "'\n"
	if err := tw.WriteHeader(&tar.Header{Name: "php", Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	_, _ = tw.Write([]byte(body))
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func newTestManager(t *testing.T, f *fakeIndex) *Manager {
	io := transport.TerminalIO{IO: &ui.IO{Out: &strings.Builder{}, Err: &strings.Builder{}, Verbosity: ui.Normal}}
	config := composerconfig.New(func(string) (string, bool) { return "", false }, false, t.TempDir())
	http, err := transport.New(transport.Settings{MaxJobs: 4}, transport.NewAuth(config, io, nil), io, transport.NewProxies(func(string) string { return "" }))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	return &Manager{HTTP: http, Index: f.server.URL, Dir: filepath.Join(root, "php"), Cache: filepath.Join(root, "cache"), Platform: testPlatform}
}

// The index picks the newest patch of a line and this platform's file, and a set without a build for the
// platform is reported as not built (StaticPHP publishes only minimal for Intel Macs).
func TestLatestPicksThePlatformBuild(t *testing.T) {
	f := newFakeIndex(t)
	m := newTestManager(t, f)
	b, err := m.Latest(context.Background(), "bulk", "8.3")
	if err != nil {
		t.Fatal(err)
	}
	if b.Version != "8.3.37" || b.Set != "bulk" || b.File != "php-8.3.37-cli-linux-x86_64.tar.gz" || !slices.Contains(b.Extensions, "intl") {
		t.Errorf("got %+v", b)
	}
	m.Platform = "macos-x86_64"
	_, err = m.Latest(context.Background(), "common", "8.4")
	var notBuilt *NotBuiltError
	if !errors.As(err, &notBuilt) || notBuilt.Set != "common" || notBuilt.Platform != "macos-x86_64" {
		t.Errorf("common on an Intel Mac: %v", err)
	}
	if b, err := m.Latest(context.Background(), "minimal", "8.4"); err != nil || b.File != "php-8.4.28-cli-macos-x86_64.tar.gz" {
		t.Errorf("minimal on an Intel Mac: %+v %v", b, err)
	}
	var unknown *UnknownLineError
	if _, err := m.Latest(context.Background(), "common", "8.1"); !errors.As(err, &unknown) || !slices.Equal(unknown.Lines, []string{"8.2", "8.3", "8.4", "8.5"}) {
		t.Errorf("8.1: %v", err)
	}
}

// A download whose SHA-256 differs from the index installs nothing, not even an empty folder.
func TestChecksumMismatchLeavesNothing(t *testing.T) {
	f := newFakeIndex(t)
	f.badSum = true
	m := newTestManager(t, f)
	b, err := m.Latest(context.Background(), "common", "8.4")
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.Install(context.Background(), b, nil)
	var mismatch *ChecksumError
	if !errors.As(err, &mismatch) || mismatch.Want != b.SHA256 {
		t.Fatalf("got %v", err)
	}
	if entries, _ := os.ReadDir(m.Dir); len(entries) != 0 {
		t.Errorf("left %v in %s", entries, m.Dir)
	}
	if entries, _ := os.ReadDir(filepath.Join(m.Cache, "common")); len(entries) != 0 {
		t.Errorf("cached a bad download: %v", entries)
	}
}

// Sets of one version live side by side, and uninstalling one set keeps the other.
func TestSetsInstallSideBySide(t *testing.T) {
	f := newFakeIndex(t)
	m := newTestManager(t, f)
	ctx := context.Background()
	for _, set := range []string{"common", "bulk"} {
		b, err := m.Latest(ctx, set, "8.4")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.Install(ctx, b, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, set := range []string{"common", "bulk"} {
		out, err := os.ReadFile(filepath.Join(m.Dir, set, "8.4.28", "php"))
		if err != nil || !strings.Contains(string(out), set+" 8.4.28") {
			t.Errorf("%s: %q %v", set, out, err)
		}
	}
	removed, err := m.Uninstall("8.4", "bulk")
	if err != nil || len(removed) != 1 || removed[0].Set != "bulk" {
		t.Fatalf("uninstall bulk: %+v %v", removed, err)
	}
	installed, err := m.Installed()
	if err != nil || len(installed) != 1 || installed[0].Set != "common" || installed[0].Version != "8.4.28" {
		t.Errorf("installed after: %+v %v", installed, err)
	}
}

// Installing a line again moves it to the newest patch and removes the older one; with an unchanged
// index it downloads nothing.
func TestInstallAgainUpgradesOrReusesTheCache(t *testing.T) {
	f := newFakeIndex(t)
	f.patch["common/8.3"] = "8.3.36"
	m := newTestManager(t, f)
	ctx := context.Background()
	install := func() Result {
		b, err := m.Latest(ctx, "common", "8.3")
		if err != nil {
			t.Fatal(err)
		}
		r, err := m.Install(ctx, b, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	install()
	delete(f.patch, "common/8.3")
	r := install()
	if r.Build.Version != "8.3.37" || !slices.Equal(r.Removed, []string{"8.3.36"}) {
		t.Errorf("upgrade: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(m.Dir, "common", "8.3.36")); !os.IsNotExist(err) {
		t.Errorf("8.3.36 still there: %v", err)
	}
	downloads := f.downloads()
	if r := install(); !r.Current || f.downloads() != downloads {
		t.Errorf("unchanged index: %+v, downloads %d then %d", r, downloads, f.downloads())
	}
	// A removed build reinstalls from the cache without a download.
	if _, err := m.Uninstall("8.3", ""); err != nil {
		t.Fatal(err)
	}
	if r := install(); r.Current || !r.Cached || f.downloads() != downloads {
		t.Errorf("reinstall: %+v, downloads %d then %d", r, downloads, f.downloads())
	}
}

// The index's version and file name become paths, so a build that would land outside Dir is refused.
func TestLatestRefusesPathsFromTheIndex(t *testing.T) {
	f := newFakeIndex(t)
	f.patch["common/8.4"] = "../../escaped"
	m := newTestManager(t, f)
	if b, err := m.Latest(context.Background(), "common", "8.4"); err == nil {
		t.Fatalf("accepted %+v", b)
	}
}
