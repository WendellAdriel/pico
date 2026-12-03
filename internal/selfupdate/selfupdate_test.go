package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

const asset = "pico_linux_amd64"

// server is a fake GitHub: the releases API and each release's binary and checksums.txt.
type server struct {
	*httptest.Server
	binaries map[string]string // tag: binary contents
	// checksums replaces a tag's checksum, for a corrupt release.
	checksums map[string]string
	pre       map[string]bool
}

func newServer(t *testing.T, binaries map[string]string, pre ...string) *server {
	t.Helper()
	s := &server{binaries: binaries, checksums: map[string]string{}, pre: map[string]bool{}}
	for _, tag := range pre {
		s.pre[tag] = true
	}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

func (s *server) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/releases" {
		var list []map[string]any
		for tag, binary := range s.binaries {
			list = append(list, map[string]any{"tag_name": tag, "draft": false, "prerelease": s.pre[tag], "assets": []map[string]any{
				{"name": asset, "size": len(binary), "browser_download_url": s.URL + "/download/" + tag + "/" + asset},
				{"name": "checksums.txt", "size": 10, "browser_download_url": s.URL + "/download/" + tag + "/checksums.txt"},
			}})
		}
		list = append(list, map[string]any{"tag_name": "v9.9.9", "draft": true}, map[string]any{"tag_name": "nightly"})
		_ = json.NewEncoder(w).Encode(list)
		return
	}
	var tag, name string
	if _, err := fmt.Sscanf(strings.ReplaceAll(r.URL.Path, "/", " "), " download %s %s", &tag, &name); err != nil || s.binaries[tag] == "" {
		http.NotFound(w, r)
		return
	}
	if name == asset {
		_, _ = w.Write([]byte(s.binaries[tag]))
		return
	}
	sum := sha256.Sum256([]byte(s.binaries[tag]))
	hash := hex.EncodeToString(sum[:])
	if s.checksums[tag] != "" {
		hash = s.checksums[tag]
	}
	_, _ = fmt.Fprintf(w, "%s  pico_v0_darwin_arm64.tar.gz\n%s  %s\n", strings.Repeat("0", 64), hash, asset)
}

func (s *server) updater(t *testing.T) *Updater {
	t.Helper()
	io := transport.TerminalIO{IO: &ui.IO{Out: &strings.Builder{}, Err: &strings.Builder{}, Verbosity: ui.Normal}}
	config := composerconfig.New(func(string) (string, bool) { return "", false }, false, t.TempDir())
	http, err := transport.New(transport.Settings{MaxJobs: 1}, transport.NewAuth(config, io, nil), io, transport.NewProxies(func(string) string { return "" }))
	if err != nil {
		t.Fatal(err)
	}
	return &Updater{HTTP: http, API: s.URL, Dir: filepath.Join(t.TempDir(), "pico"), Asset: asset}
}

func TestLatestFollowsTheChannel(t *testing.T) {
	s := newServer(t, map[string]string{"v0.1.0": "a", "v0.2.0": "b", "v0.3.0-rc.1": "c", "v0.1.1": "d"}, "v0.3.0-rc.1")
	releases, err := s.updater(t).Releases(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if latest, _ := Latest(releases, Stable); latest.Tag != "v0.2.0" {
		t.Errorf("stable latest %q", latest.Tag)
	}
	if latest, _ := Latest(releases, Preview); latest.Tag != "v0.3.0-rc.1" {
		t.Errorf("preview latest %q", latest.Tag)
	}
	if found, ok := Find(releases, "v0.1.1"); !ok || found.Tag != "v0.1.1" {
		t.Errorf("Find v0.1.1: %v %v", found, ok)
	}
	if _, ok := Find(releases, "v9.9.9"); ok {
		t.Error("a draft was offered")
	}
}

func TestUpdateReplacesTheTargetAndKeepsABackup(t *testing.T) {
	s := newServer(t, map[string]string{"v0.1.0": "old binary", "v0.2.0": "new binary"})
	u := s.updater(t)
	target := filepath.Join(t.TempDir(), "pico")
	if err := os.WriteFile(target, []byte("old binary"), 0o751); err != nil {
		t.Fatal(err)
	}
	releases, err := u.Releases(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	next, _ := Find(releases, "v0.2.0")
	file, err := u.Download(context.Background(), next, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	backup := u.Backup("v0.1.0", target)
	if err := Install(file, target, backup, false); err != nil {
		t.Fatal(err)
	}
	assertFile(t, target, "new binary", 0o751)
	assertFile(t, backup, "old binary", 0o751)
	if filepath.Base(backup) != "v0.1.0-old" || filepath.Dir(backup) != u.Dir {
		t.Errorf("backup at %s", backup)
	}
	if entries, _ := os.ReadDir(filepath.Dir(target)); len(entries) != 1 {
		t.Errorf("left files next to the target: %v", entries)
	}
}

func TestAChecksumMismatchLeavesTheTargetAlone(t *testing.T) {
	s := newServer(t, map[string]string{"v0.2.0": "new binary"})
	s.checksums["v0.2.0"] = strings.Repeat("ab", 32)
	u := s.updater(t)
	target := filepath.Join(t.TempDir(), "pico")
	if err := os.WriteFile(target, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	releases, _ := u.Releases(context.Background())
	next, _ := Find(releases, "v0.2.0")
	_, err := u.Download(context.Background(), next, target, nil)
	var mismatch *ChecksumError
	if !errors.As(err, &mismatch) || mismatch.Want != strings.Repeat("ab", 32) {
		t.Fatalf("got %v, want a checksum error", err)
	}
	assertFile(t, target, "old binary", 0o755)
	if entries, _ := os.ReadDir(filepath.Dir(target)); len(entries) != 1 {
		t.Errorf("the download was not removed: %v", entries)
	}
}

// On Windows the running executable can't be replaced, only renamed, so it moves aside first.
func TestWindowsRenamesTheRunningBinaryAside(t *testing.T) {
	dir := t.TempDir()
	target, file := filepath.Join(dir, "pico.exe"), filepath.Join(dir, "download")
	for path, content := range map[string]string{target: "old", file: "new", target + ".old": "stale"} {
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := Install(file, target, "", true); err != nil {
		t.Fatal(err)
	}
	assertFile(t, target, "new", 0o755)
	assertFile(t, target+".old", "old", 0o755)
}

func TestRollbackRestoresTheNewestVerifiedBackup(t *testing.T) {
	s := newServer(t, map[string]string{"v0.1.0": "one", "v0.1.2": "two", "v0.2.0": "three"})
	u := s.updater(t)
	if _, _, err := u.Rollback(context.Background(), "unused"); !errors.Is(err, ErrNoBackup) {
		t.Fatalf("rollback without backups: %v", err)
	}
	if err := os.MkdirAll(u.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for tag, content := range map[string]string{"v0.1.0": "one", "v0.1.2": "two", "v0.10.0-rc.1": "x"} {
		if err := os.WriteFile(filepath.Join(u.Dir, tag+"-old"), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if versions := u.Backups(); strings.Join(versions, " ") != "v0.1.0 v0.1.2 v0.10.0-rc.1" {
		t.Fatalf("backups %v", versions)
	}
	// v0.10.0-rc.1 has no release to check it against, so the rollback fails before touching anything.
	target := filepath.Join(t.TempDir(), "pico")
	if err := os.WriteFile(target, []byte("three"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := u.Rollback(context.Background(), target); err == nil || !strings.Contains(err.Error(), "v0.10.0-rc.1") {
		t.Fatalf("rollback to an unknown release: %v", err)
	}
	assertFile(t, target, "three", 0o755)
	if err := os.Remove(filepath.Join(u.Dir, "v0.10.0-rc.1-old")); err != nil {
		t.Fatal(err)
	}
	// A backup that changed since it was written fails its release's checksum.
	if err := os.WriteFile(filepath.Join(u.Dir, "v0.1.2-old"), []byte("tampered"), 0o755); err != nil {
		t.Fatal(err)
	}
	var mismatch *ChecksumError
	if _, _, err := u.Rollback(context.Background(), target); !errors.As(err, &mismatch) {
		t.Fatalf("rollback to a tampered backup: %v", err)
	}
	if err := os.WriteFile(filepath.Join(u.Dir, "v0.1.2-old"), []byte("two"), 0o755); err != nil {
		t.Fatal(err)
	}
	version, _, err := u.Rollback(context.Background(), target)
	if err != nil || version != "v0.1.2" {
		t.Fatalf("rollback: %q %v", version, err)
	}
	assertFile(t, target, "two", 0o755)
	if strings.Join(u.Backups(), " ") != "v0.1.0" {
		t.Errorf("the used backup was kept: %v", u.Backups())
	}
}

func TestCleanBackupsKeepsTheOneAsked(t *testing.T) {
	u := &Updater{Dir: t.TempDir()}
	for _, tag := range []string{"v0.1.0", "v0.1.2", "v0.2.0"} {
		if err := os.WriteFile(filepath.Join(u.Dir, tag+"-old"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := u.CleanBackups("v0.2.0")
	if err != nil || len(removed) != 2 || strings.Join(u.Backups(), " ") != "v0.2.0" {
		t.Fatalf("removed %v (%v), left %v", removed, err, u.Backups())
	}
}

func TestTheChannelLivesInPicosFolder(t *testing.T) {
	u := &Updater{Dir: filepath.Join(t.TempDir(), "pico")}
	if u.Channel() != Stable {
		t.Errorf("default channel %q", u.Channel())
	}
	changed, err := u.SetChannel(Preview)
	if err != nil || !changed || u.Channel() != Preview {
		t.Fatalf("set preview: %v %v %q", changed, err, u.Channel())
	}
	if changed, _ := u.SetChannel(Preview); changed {
		t.Error("setting the same channel reported a change")
	}
	assertFile(t, filepath.Join(u.Dir, "update-channel"), "preview\n", 0o644)
}

func TestTargetFollowsPicoSettingOnly(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real-pico")
	if err := os.WriteFile(real, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "pico")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"COMPOSER_SELF_UPDATE_TARGET": filepath.Join(dir, "composer.phar")}
	getenv := func(key string) (string, bool) { v, ok := env[key]; return v, ok }
	if target, err := Target(getenv, link); err != nil || target != real {
		t.Errorf("target %q %v, want the resolved executable", target, err)
	}
	env["PICO_SELF_UPDATE_TARGET"] = filepath.Join(dir, "elsewhere")
	if target, _ := Target(getenv, link); target != env["PICO_SELF_UPDATE_TARGET"] {
		t.Errorf("target %q ignores PICO_SELF_UPDATE_TARGET", target)
	}
}

func TestCheckWritableNamesHomebrewInstalls(t *testing.T) {
	var unwritable *UnwritableError
	if err := CheckWritable("/opt/homebrew/Cellar/pico/0.1.0/bin/pico"); !errors.As(err, &unwritable) || !unwritable.Homebrew {
		t.Errorf("Homebrew install: %v", err)
	}
	if err := CheckWritable(filepath.Join(t.TempDir(), "pico")); err != nil {
		t.Errorf("writable folder: %v", err)
	}
	if os.Geteuid() != 0 {
		readOnly := t.TempDir()
		if err := os.Chmod(readOnly, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(readOnly, 0o755) })
		if err := CheckWritable(filepath.Join(readOnly, "pico")); !errors.As(err, &unwritable) || unwritable.Homebrew {
			t.Errorf("read-only folder: %v", err)
		}
	}
}

func assertFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path) // #nosec G304 -- the test's own file.
	if string(data) != content || info.Mode().Perm() != mode {
		t.Errorf("%s holds %q with mode %o, want %q with %o", path, data, info.Mode().Perm(), content, mode)
	}
}
