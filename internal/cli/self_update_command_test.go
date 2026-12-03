package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/release"
)

// selfUpdateSetup serves fake GitHub releases of Pico and returns the options that point self-update at
// them, with the binary it replaces and Pico's data folder. The running Pico is v1.2.3.
type selfUpdateSetup struct {
	target, dataDir string
	options         []runOption
	// corrupt names a tag whose checksums.txt does not match its binary.
	corrupt string
	// noBinary names a tag whose release has no binary for this platform.
	noBinary string
}

func newSelfUpdate(t *testing.T, binaries map[string]string) *selfUpdateSetup {
	t.Helper()
	asset, err := release.AssetName(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skip(err)
	}
	s := &selfUpdateSetup{target: filepath.Join(t.TempDir(), "pico"), dataDir: t.TempDir()}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/releases" {
			var list []map[string]any
			for tag, binary := range binaries {
				assets := []map[string]any{
					{"name": "checksums.txt", "size": 100, "browser_download_url": "http://" + r.Host + "/download/" + tag + "/checksums.txt"},
				}
				if tag != s.noBinary {
					assets = append(assets, map[string]any{"name": asset, "size": len(binary), "browser_download_url": "http://" + r.Host + "/download/" + tag + "/" + asset})
				}
				list = append(list, map[string]any{"tag_name": tag, "prerelease": strings.Contains(tag, "-"), "assets": assets})
			}
			_ = json.NewEncoder(w).Encode(list)
			return
		}
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/download/"), "/")
		binary, ok := binaries[parts[0]]
		if !ok || len(parts) != 2 {
			http.NotFound(w, r)
			return
		}
		if parts[1] == asset {
			_, _ = w.Write([]byte(binary))
			return
		}
		sum := sha256.Sum256([]byte(binary))
		if parts[0] == s.corrupt {
			sum = sha256.Sum256([]byte("something else"))
		}
		_, _ = fmt.Fprintf(w, "%s  %s\n", hex.EncodeToString(sum[:]), asset)
	}))
	t.Cleanup(server.Close)
	home := t.TempDir()
	writeFile(t, filepath.Join(home, "config.json"), []byte(`{"config":{"secure-http":false}}`))
	writeFile(t, s.target, []byte("v1.2.3 binary"))
	s.options = []runOption{withEnv("COMPOSER_TESTS_ARE_RUNNING", "1"), withEnv("PICO_SELF_UPDATE_API", server.URL),
		withEnv("PICO_SELF_UPDATE_TARGET", s.target), withEnv("COMPOSER_HOME", home), withEnv("COMPOSER_DATA_DIR", s.dataDir),
		withEnv("COMPOSER_SELF_UPDATE_TARGET", filepath.Join(home, "composer.phar"))}
	return s
}

func (s *selfUpdateSetup) run(t *testing.T, args []string, options ...runOption) result {
	t.Helper()
	return runApp(t, append([]string{"self-update"}, args...), append(s.options, options...)...)
}

func drawnOptions() []runOption {
	return []runOption{withTerminals(), withEnv("TERM", "xterm-256color"), withEnv("COLUMNS", "100")}
}

func readString(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- the test's own file.
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// Piped output keeps Composer's sentences with Pico's name and tags, and a backup makes the way back.
func TestSelfUpdateReplacesTheBinaryAndRollsBack(t *testing.T) {
	s := newSelfUpdate(t, map[string]string{"v1.2.3": "v1.2.3 binary", "v1.3.0": "v1.3.0 binary", "v1.4.0-rc.1": "preview"})
	r := s.run(t, nil)
	if r.code != 0 || r.stdout != "Upgrading to version v1.3.0 (stable channel).\n" ||
		!strings.Contains(r.stderr, "Use pico self-update --rollback to return to version v1.2.3\n") {
		t.Fatalf("code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	if got := readString(t, s.target); got != "v1.3.0 binary" {
		t.Fatalf("target holds %q", got)
	}
	if got := readString(t, filepath.Join(s.dataDir, "pico", "v1.2.3-old")); got != "v1.2.3 binary" {
		t.Errorf("backup holds %q", got)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(s.target), "..", "composer.phar")); err == nil {
		t.Error("COMPOSER_SELF_UPDATE_TARGET was written")
	}

	r = s.run(t, []string{"--rollback"})
	if r.code != 0 || !strings.Contains(r.stderr, "Rolling back to version v1.2.3.") || readString(t, s.target) != "v1.2.3 binary" {
		t.Fatalf("rollback: code %d, stderr %q, target %q", r.code, r.stderr, readString(t, s.target))
	}
	if r := s.run(t, []string{"-r"}); r.code != 1 || !strings.Contains(r.stderr, "no installation to roll back to") {
		t.Errorf("second rollback: code %d, stderr %q", r.code, r.stderr)
	}
}

func TestSelfUpdateFollowsTheChannelAndVersion(t *testing.T) {
	s := newSelfUpdate(t, map[string]string{"v1.2.3": "v1.2.3 binary", "v1.2.0": "old", "v1.4.0-rc.1": "preview"})
	writeFile(t, filepath.Join(s.dataDir, "pico", "v1.0.0-old"), []byte("older"))
	writeFile(t, filepath.Join(s.dataDir, "pico", "v1.1.0-old"), []byte("old"))
	// As in Composer, --clean-backups keeps the newest backup and runs after the current-version line.
	r := s.run(t, []string{"--clean-backups"})
	current := strings.Index(r.stderr, "You are already using the latest available Pico version v1.2.3 (stable channel).")
	if removing := strings.Index(r.stderr, "Removing: "); r.code != 0 || current < 0 || removing < current || strings.Contains(r.stderr, "v1.1.0-old") {
		t.Errorf("current: code %d, stderr %q", r.code, r.stderr)
	}
	r = s.run(t, []string{"--preview", "--set-channel-only"})
	if r.code != 0 || !strings.Contains(r.stderr, `Storing "preview" as default update channel for the next self-update run.`) || readString(t, s.target) != "v1.2.3 binary" {
		t.Fatalf("set-channel-only: code %d, stderr %q", r.code, r.stderr)
	}
	if r := s.run(t, nil); r.stdout != "Upgrading to version v1.4.0-rc.1 (preview channel).\n" || readString(t, s.target) != "preview" {
		t.Errorf("preview update: stdout %q, stderr %q", r.stdout, r.stderr)
	}
	if r := s.run(t, []string{"1.2.0"}); r.code != 0 || readString(t, s.target) != "old" {
		t.Errorf("explicit version: code %d, stderr %q", r.code, r.stderr)
	}
	if r := s.run(t, []string{"v9.0.0"}); r.code != 1 || !strings.Contains(r.stderr, `Version "v9.0.0" could not be found.`) {
		t.Errorf("unknown version: code %d, stderr %q", r.code, r.stderr)
	}
	// The first channel in Composer's list wins.
	if r := s.run(t, []string{"--preview", "--stable", "--set-channel-only"}); !strings.Contains(r.stderr, `Storing "stable"`) {
		t.Errorf("both channels: stderr %q", r.stderr)
	}
}

// A release without this platform's binary fails at once, piped or drawn, and leaves the binary alone.
func TestSelfUpdateFailsForAReleaseWithoutThisPlatform(t *testing.T) {
	s := newSelfUpdate(t, map[string]string{"v1.2.3": "v1.2.3 binary", "v1.3.0": "v1.3.0 binary"})
	s.noBinary = "v1.3.0"
	for _, options := range [][]runOption{nil, drawnOptions()} {
		done := make(chan result, 1)
		go func() { done <- s.run(t, nil, options...) }()
		select {
		case r := <-done:
			if r.code != 1 || !strings.Contains(r.stdout+r.stderr, "has no") || readString(t, s.target) != "v1.2.3 binary" {
				t.Errorf("code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("self-update hangs")
		}
	}
}

func TestSelfUpdateRejectsComposerOnlyOptions(t *testing.T) {
	s := newSelfUpdate(t, map[string]string{"v1.3.0": "new"})
	for option, line := range map[string]string{
		"--snapshot":    "Pico has no snapshot channel: use --stable or --preview.",
		"--2.2":         "Pico has no 2.2 LTS channel: use --stable or --preview.",
		"--update-keys": "Pico has no signing keys to update",
	} {
		if r := s.run(t, []string{option}); r.code != 1 || !strings.Contains(r.stderr, line) {
			t.Errorf("%s: code %d, stderr %q", option, r.code, r.stderr)
		}
	}
	if r := s.run(t, []string{strings.Repeat("a1", 20)}); r.code != 1 || !strings.Contains(r.stderr, "specific SHA-1") {
		t.Errorf("sha: code %d, stderr %q", r.code, r.stderr)
	}
	if readString(t, s.target) != "v1.2.3 binary" {
		t.Error("a rejected option changed the binary")
	}
}

// On a color terminal self-update draws Pico's design (kickoff mockups).
func TestSelfUpdateDrawsPicosDesign(t *testing.T) {
	s := newSelfUpdate(t, map[string]string{"v1.2.3": "v1.2.3 binary", "v1.3.0": "v1.3.0 binary"})
	s.corrupt = "v1.3.0"
	r := s.run(t, nil, drawnOptions()...)
	out := ansi.Strip(r.stdout + r.stderr)
	if r.code != 1 || !strings.Contains(out, "self-update  v1.2.3 → v1.3.0 · stable") || !strings.Contains(out, "The download doesn't match checksums.txt") ||
		strings.Contains(out, "Upgrading to version") || readString(t, s.target) != "v1.2.3 binary" {
		t.Fatalf("checksum mismatch: code %d\n%s", r.code, out)
	}
	s.corrupt = ""
	r = s.run(t, nil, drawnOptions()...)
	// The download is too small for the bar to draw a frame, but its renderer hides the cursor while it runs.
	const barStarted = "\x1b[?25l"
	if !strings.Contains(r.stderr, barStarted) {
		t.Errorf("update started no progress bar: %q", r.stderr)
	}
	out = ansi.Strip(r.stdout + r.stderr)
	for _, want := range []string{"✓ Checksum matches checksums.txt", "✓ Backed up v1.2.3 to", "Updated to v1.3.0", "Pico v1.2.3 → v1.3.0", "› pico self-update --rollback"} {
		if !strings.Contains(out, want) {
			t.Errorf("update lacks %q:\n%s", want, out)
		}
	}
	r = s.run(t, []string{"--rollback"}, drawnOptions()...)
	out = ansi.Strip(r.stdout + r.stderr)
	if r.code != 0 || !strings.Contains(out, "Rolled back to v1.2.3") || !strings.Contains(out, "Checksum matches v1.2.3's checksums.txt") {
		t.Errorf("rollback: code %d\n%s", r.code, out)
	}
	r = s.run(t, []string{"--no-progress"}, drawnOptions()...)
	if out := ansi.Strip(r.stdout + r.stderr); r.code != 0 || strings.Contains(r.stderr, barStarted) || !strings.Contains(out, "Updated to v1.3.0") {
		t.Errorf("--no-progress: code %d\n%s", r.code, out)
	}
	s.run(t, []string{"--rollback"})
	r = s.run(t, []string{"--preview", "--set-channel-only"}, drawnOptions()...)
	if out := ansi.Strip(r.stdout); !strings.Contains(out, "self-update  --preview --set-channel-only\n") || !strings.Contains(out, "Channel set to preview") {
		t.Errorf("set-channel-only:\n%s", out)
	}
	r = s.run(t, []string{"--snapshot"}, drawnOptions()...)
	if out := ansi.Strip(r.stdout + r.stderr); r.code != 1 || !strings.Contains(out, "Pico has no snapshot channel") || strings.Contains(out, "use --stable or --preview") {
		t.Errorf("--snapshot: code %d\n%s", r.code, out)
	}
}

func TestSelfUpdateNotesANewerPreview(t *testing.T) {
	s := newSelfUpdate(t, map[string]string{"v1.2.3": "v1.2.3 binary", "v1.3.0-beta.1": "preview"})
	r := runApp(t, []string{"selfupdate"}, append(s.options, drawnOptions()...)...)
	out := ansi.Strip(r.stdout + r.stderr)
	if r.code != 0 || !strings.Contains(out, "Pico v1.2.3 is the latest stable release") || !strings.Contains(out, "A preview is out: v1.3.0-beta.1") {
		t.Errorf("code %d\n%s", r.code, out)
	}
}
