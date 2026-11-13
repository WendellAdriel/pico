package install

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/vcs"
)

func gitEnviron(home string) []string {
	return append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME="+home, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
}

// upstream makes a git repository with two commits and returns its path and both hashes.
func upstream(t *testing.T, environ []string) (string, []string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "upstream")
	run := func(args ...string) string {
		cmd := exec.CommandContext(t.Context(), "git", args...) // #nosec G204 -- git with test arguments.
		cmd.Dir, cmd.Env = dir, environ
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	run("init", "-q", "-b", "main")
	var refs []string
	for i, content := range []string{"one\n", "two\n"} {
		if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		run("add", ".")
		run("commit", "-q", "-m", "commit "+string(rune('1'+i)))
		refs = append(refs, run("rev-parse", "HEAD"))
	}
	return dir, refs
}

func gitPackage(url, version, reference string) json.RawMessage {
	return json.RawMessage(`{"name": "acme/checkout", "version": "` + version + `", "source": {"type": "git", "url": "` + url + `", "reference": "` + reference + `"},
		"dist": {"type": "zip", "url": "https://example.invalid/x.zip", "reference": "` + reference + `"}}`)
}

// Source installs clone into staging and update in place, so files the user added survive an update.
func TestSourceExecuteMatchesComposer(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	home := t.TempDir()
	environ := gitEnviron(home)
	repo, refs := upstream(t, environ)
	steps := [][]step{
		{{Op: "install", Package: gitPackage(repo, "1.0.0", refs[0])}},
		{{Op: "update", Initial: "acme/checkout", Package: gitPackage(repo, "1.1.0", refs[1])}},
	}
	composerProject, picoProject := sourceProject(t), sourceProject(t)
	for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "GIT_CONFIG_NOSYSTEM"} {
		t.Setenv(k, map[string]string{"HOME": home, "XDG_CONFIG_HOME": home, "GIT_CONFIG_NOSYSTEM": "1"}[k])
	}
	var want []stepResult
	testphp.Composer(t, executeScript, map[string]any{"dir": composerProject, "steps": steps}, &want)
	if len(want) != len(steps) || !strings.Contains(want[0].Output, "Cloning "+refs[0][:10]) || !strings.Contains(want[1].Output, "Checking out "+refs[1][:10]) {
		t.Fatalf("Composer printed %v", want)
	}

	t.Chdir(picoProject)
	vendor := filepath.Join(picoProject, "vendor")
	for i, stepOps := range steps {
		var errOut bytes.Buffer
		m := newManager(picoProject, &errOut)
		m.PreferredInstall = "source"
		m.Git = gitDownloader(t, m.IO, environ)
		local := localRepository(t, vendor)
		if err := m.Execute(local, operations(t, local, stepOps), true); err != nil {
			t.Fatalf("step %d: %v\n%s", i, err, errOut.String())
		}
		if got := errOut.String(); got != ui.Format(want[i].Output, false) {
			t.Errorf("step %d output\n got: %q\nwant: %q", i, got, want[i].Output)
		}
		if i == 0 {
			if err := os.WriteFile(filepath.Join(vendor, "acme", "checkout", "mine.txt"), []byte("local"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if data, err := os.ReadFile(filepath.Join(vendor, "acme", "checkout", "mine.txt")); err != nil || string(data) != "local" {
		t.Fatalf("the update did not keep the untracked file: %v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(vendor, "acme", "checkout", "file.txt")); string(data) != "two\n" {
		t.Fatalf("file.txt is %q after the update", data)
	}
}

func sourceProject(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "project")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name": "acme/app", "version": "1.0.0", "config": {"preferred-install": "source"}}`
	if err := os.WriteFile(filepath.Join(dir, "composer.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func gitDownloader(t *testing.T, io *ui.IO, environ []string) *vcs.GitDownloader {
	t.Helper()
	cfg := composerconfig.New(func(string) (string, bool) { return "", false }, false, t.TempDir())
	values, err := phpjson.DecodeString(`{"config":{"cache-vcs-dir":"`+filepath.ToSlash(t.TempDir())+`"}}`, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Merge(values.(*phpjson.Array), "test"); err != nil {
		t.Fatal(err)
	}
	terminal := transport.TerminalIO{IO: io}
	settings, err := transport.SettingsFrom(cfg, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	client, err := transport.New(settings, transport.NewAuth(cfg, terminal, nil), terminal, transport.NewProxies(func(string) string { return "" }))
	if err != nil {
		t.Fatal(err)
	}
	return vcs.NewGitDownloader(t.Context(), &vcs.Env{IO: terminal, Config: cfg, Downloader: client, Environ: environ})
}
