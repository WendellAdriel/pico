package vcs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// scriptedIO answers prompts from a list and records everything written.
type scriptedIO struct {
	interactive bool
	answers     []string
	out         strings.Builder
}

func (s *scriptedIO) Interactive() bool { return s.interactive }

func (s *scriptedIO) WriteErrorAt(_ ui.Verbosity, message string) { s.out.WriteString(message + "\n") }

func (s *scriptedIO) Ask(_ context.Context, q ui.Question, fallback string) (string, error) {
	if q.Lead != "" {
		s.out.WriteString(q.Lead + "\n")
	}
	s.out.WriteString(q.Composer + "\n")
	if len(s.answers) == 0 {
		return fallback, nil
	}
	answer := s.answers[0]
	s.answers = s.answers[1:]
	return answer, nil
}

func (s *scriptedIO) Choose(ctx context.Context, q ui.Question, fallback string) (string, error) {
	return s.Ask(ctx, q, fallback)
}

func (s *scriptedIO) AskSecret(context.Context, ui.Question) (string, error) { return "", nil }

func (s *scriptedIO) Confirm(_ context.Context, _ ui.Question, fallback bool) (bool, error) {
	return fallback, nil
}

func gitEnviron(t *testing.T) []string {
	t.Helper()
	home := t.TempDir()
	return append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME="+home, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
}

func newDownloader(t *testing.T, io *scriptedIO, config string) *GitDownloader {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	cfg := composerconfig.New(func(string) (string, bool) { return "", false }, false, t.TempDir())
	values, err := phpjson.DecodeString(`{"config":{"cache-vcs-dir":`+jsonQuote(t.TempDir())+config+`}}`, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Merge(values.(*phpjson.Array), "test"); err != nil {
		t.Fatal(err)
	}
	lookup := func(string) (string, bool) { return "", false }
	auth := transport.NewAuth(cfg, io, nil)
	settings, err := transport.SettingsFrom(cfg, lookup)
	if err != nil {
		t.Fatal(err)
	}
	dl, err := transport.New(settings, auth, io, transport.NewProxies(func(string) string { return "" }))
	if err != nil {
		t.Fatal(err)
	}
	return NewGitDownloader(t.Context(), &Env{IO: io, Config: cfg, Downloader: dl, Environ: gitEnviron(t)})
}

func jsonQuote(s string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) + `"`
}

// upstream is a repository with two commits on main and a tag on the first.
type upstream struct {
	dir           string
	first, second string
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...) // #nosec G204 -- git with test arguments.
	cmd.Dir = dir
	cmd.Env = gitEnviron(t)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeRepoFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newUpstream(t *testing.T) upstream {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "-b", "main")
	writeRepoFile(t, filepath.Join(dir, "a.php"), "one")
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-q", "-m", "first")
	runGit(t, dir, "tag", "1.0.0")
	first := runGit(t, dir, "rev-parse", "HEAD")
	writeRepoFile(t, filepath.Join(dir, "a.php"), "two")
	runGit(t, dir, "commit", "-q", "-am", "second <change>")
	return upstream{dir: dir, first: first, second: runGit(t, dir, "rev-parse", "HEAD")}
}

func (u upstream) pkg(version, ref string) SourcePackage {
	return SourcePackage{Name: "acme/lib", PrettyName: "acme/lib", PrettyVersion: version, FullPrettyVersion: version, Dev: strings.HasPrefix(version, "dev-"), URLs: []string{u.dir}, SourceURL: u.dir, Reference: ref}
}

func installed(t *testing.T, d *GitDownloader, pkg SourcePackage) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vendor", "acme", "lib")
	if err := d.Prepare(t.Context(), "install", pkg, path); err != nil {
		t.Fatal(err)
	}
	if err := d.Install(t.Context(), pkg, path); err != nil {
		t.Fatal(err)
	}
	return path
}

func readRepoFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- a test checkout.
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestGitInstallAndUpdate(t *testing.T) {
	up := newUpstream(t)
	io := &scriptedIO{}
	d := newDownloader(t, io, "")
	path := installed(t, d, up.pkg("1.0.0", up.first))
	if got := readRepoFile(t, filepath.Join(path, "a.php")); got != "one" {
		t.Fatalf("a.php = %q", got)
	}
	if got := runGit(t, path, "remote", "get-url", "origin"); got != up.dir {
		t.Fatalf("origin = %q", got)
	}
	if !strings.Contains(io.out.String(), "Cloning "+up.first[:10]) {
		t.Fatalf("output %q", io.out.String())
	}

	target := up.pkg("dev-main", up.second)
	if err := d.Prepare(t.Context(), "update", target, path); err != nil {
		t.Fatal(err)
	}
	if err := d.Update(t.Context(), up.pkg("1.0.0", up.first), target, path); err != nil {
		t.Fatal(err)
	}
	if err := d.Cleanup(t.Context(), "update", path); err != nil {
		t.Fatal(err)
	}
	if got := readRepoFile(t, filepath.Join(path, "a.php")); got != "two" {
		t.Fatalf("a.php after update = %q", got)
	}
	if got := runGit(t, path, "rev-parse", "--abbrev-ref", "HEAD"); got != "main" {
		t.Fatalf("branch = %q, want main", got)
	}
	if !strings.Contains(io.out.String(), "Pulling in changes:") || !strings.Contains(io.out.String(), `second \<change>`) {
		t.Fatalf("commit log missing from %q", io.out.String())
	}
}

func TestGitInstallErrors(t *testing.T) {
	up := newUpstream(t)
	io := &scriptedIO{}
	d := newDownloader(t, io, "")
	pkg := up.pkg("1.0.0", "")
	path := filepath.Join(t.TempDir(), "lib")
	var argErr *ArgumentError
	if err := d.Install(t.Context(), pkg, path); !errors.As(err, &argErr) || argErr.Message != "Package acme/lib is missing reference information" {
		t.Fatalf("err = %v", err)
	}

	pkg = up.pkg("1.0.0", up.first)
	pkg.URLs = []string{filepath.Join(t.TempDir(), "missing"), up.dir}
	if err := d.Install(t.Context(), pkg, path); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(io.out.String(), "    Failed, trying the next URL") {
		t.Fatalf("output %q", io.out.String())
	}

	gone := up.pkg("1.0.0", strings.Repeat("ab", 20))
	other := filepath.Join(t.TempDir(), "lib")
	if err := d.Install(t.Context(), gone, other); err == nil || !strings.Contains(err.Error(), "Failed to execute git checkout "+gone.Reference+" -- && git reset --hard "+gone.Reference+" --") {
		t.Fatalf("err = %v", err)
	}
}

func TestGitUpdateWithoutMetadata(t *testing.T) {
	up := newUpstream(t)
	d := newDownloader(t, &scriptedIO{}, "")
	path := t.TempDir()
	err := d.Update(t.Context(), up.pkg("1.0.0", up.first), up.pkg("dev-main", up.second), path)
	if err == nil || err.Error() != "The .git directory is missing from "+path+", see https://getcomposer.org/commit-deps for more information" {
		t.Fatalf("err = %v", err)
	}
}

func TestGitLocalChanges(t *testing.T) {
	up := newUpstream(t)
	d := newDownloader(t, &scriptedIO{}, "")
	path := installed(t, d, up.pkg("1.0.0", up.first))
	if changes, err := d.LocalChanges(t.Context(), path); err != nil || changes != "" {
		t.Fatalf("clean checkout: %q, %v", changes, err)
	}
	writeRepoFile(t, filepath.Join(path, "a.php"), "edited")
	writeRepoFile(t, filepath.Join(path, "untracked.php"), "new")
	if changes, err := d.LocalChanges(t.Context(), path); err != nil || changes != "M a.php" {
		t.Fatalf("changes = %q, %v", changes, err)
	}
	if changes, err := d.LocalChanges(t.Context(), t.TempDir()); err != nil || changes != "" {
		t.Fatalf("no checkout: %q, %v", changes, err)
	}
}

func TestGitCleanChangesFollowsDiscardChanges(t *testing.T) {
	up := newUpstream(t)
	for _, tc := range []struct {
		name, config, want string
		update             bool
	}{
		{name: "refuse", config: "", want: "uncommitted"},
		{name: "discard", config: `,"discard-changes":true`, want: "one"},
		{name: "stash", config: `,"discard-changes":"stash"`, want: "edited", update: true},
		{name: "stash on uninstall", config: `,"discard-changes":"stash"`, want: "uncommitted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDownloader(t, &scriptedIO{}, tc.config)
			path := installed(t, d, up.pkg("1.0.0", up.first))
			writeRepoFile(t, filepath.Join(path, "a.php"), "edited")
			operation := "uninstall"
			if tc.update {
				operation = "update"
			}
			err := d.Prepare(t.Context(), operation, up.pkg("1.0.0", up.first), path)
			if tc.want == "uncommitted" {
				if err == nil || err.Error() != "Source directory "+path+" has uncommitted changes." {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := d.Cleanup(t.Context(), operation, path); err != nil {
				t.Fatal(err)
			}
			if got := readRepoFile(t, filepath.Join(path, "a.php")); got != tc.want {
				t.Fatalf("a.php = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGitStashSurvivesUpdate(t *testing.T) {
	up := newUpstream(t)
	io := &scriptedIO{}
	d := newDownloader(t, io, `,"discard-changes":"stash"`)
	path := installed(t, d, up.pkg("1.0.0", up.first))
	writeRepoFile(t, filepath.Join(path, "b.php"), "local")
	runGit(t, path, "add", "b.php")
	target := up.pkg("dev-main", up.second)
	if err := d.Prepare(t.Context(), "update", target, path); err != nil {
		t.Fatal(err)
	}
	if err := d.Update(t.Context(), up.pkg("1.0.0", up.first), target, path); err != nil {
		t.Fatal(err)
	}
	if err := d.Cleanup(t.Context(), "update", path); err != nil {
		t.Fatal(err)
	}
	if readRepoFile(t, filepath.Join(path, "a.php")) != "two" || readRepoFile(t, filepath.Join(path, "b.php")) != "local" {
		t.Fatal("the update or the stashed file is missing")
	}
	if !strings.Contains(io.out.String(), "Re-applying stashed changes") {
		t.Fatalf("output %q", io.out.String())
	}
}

func TestGitCleanChangesAsks(t *testing.T) {
	up := newUpstream(t)
	io := &scriptedIO{interactive: true, answers: []string{"?", "v", "n"}}
	d := newDownloader(t, io, "")
	path := installed(t, d, up.pkg("1.0.0", up.first))
	writeRepoFile(t, filepath.Join(path, "a.php"), "edited")
	if err := d.CleanChanges(t.Context(), up.pkg("1.0.0", up.first), path, true); !errors.Is(err, ErrUpdateAborted) {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{"acme/lib has modified files:", "    M a.php", "Discard changes [y,n,v,d,s,?]?", "    s - stash changes and try to reapply them after the update"} {
		if !strings.Contains(io.out.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, io.out.String())
		}
	}

	io.answers = []string{"y"}
	if err := d.CleanChanges(t.Context(), up.pkg("1.0.0", up.first), path, false); err != nil {
		t.Fatal(err)
	}
	if got := readRepoFile(t, filepath.Join(path, "a.php")); got != "one" {
		t.Fatalf("a.php = %q", got)
	}
}

func TestGitUnpushedChanges(t *testing.T) {
	up := newUpstream(t)
	for _, tc := range []struct{ config, want string }{
		{config: "", want: "has unpushed changes"},
		// Without a TTY, discard-changes true lets the update go ahead, as in Composer.
		{config: `,"discard-changes":true`, want: ""},
	} {
		d := newDownloader(t, &scriptedIO{}, tc.config)
		path := installed(t, d, up.pkg("dev-main", up.second))
		runGit(t, path, "checkout", "-q", "-b", "local")
		writeRepoFile(t, filepath.Join(path, "a.php"), "committed")
		runGit(t, path, "commit", "-q", "-am", "local")
		err := d.CleanChanges(t.Context(), up.pkg("dev-main", up.second), path, true)
		if tc.want == "" {
			if err != nil {
				t.Fatal(err)
			}
			continue
		}
		want := "Source directory " + path + " has unpushed changes on the current branch: \nBranch local could not be found on any remote and appears to be unpushed"
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v", err)
		}
	}
}

func TestFetchRefOrSyncMirror(t *testing.T) {
	up := newUpstream(t)
	d := newDownloader(t, &scriptedIO{}, "")
	mirror := filepath.Join(t.TempDir(), "mirror")
	if ok, err := d.git.FetchRefOrSyncMirror(t.Context(), up.dir, mirror, up.second, "dev-main"); err != nil || !ok {
		t.Fatalf("first sync: %v, %v", ok, err)
	}
	runGit(t, up.dir, "tag", "2.0.0", up.second)
	if ok, err := d.git.FetchRefOrSyncMirror(t.Context(), up.dir, mirror, up.second, "2.0.0"); err != nil || !ok {
		t.Fatalf("cached ref: %v, %v", ok, err)
	}
	if got := runGit(t, mirror, "tag"); !strings.Contains(got, "2.0.0") {
		t.Fatalf("the mirror did not sync the new tag: %q", got)
	}
	if ok, err := d.git.FetchRefOrSyncMirror(t.Context(), up.dir, mirror, strings.Repeat("cd", 20), ""); err != nil || ok {
		t.Fatalf("unknown ref: %v, %v", ok, err)
	}
}

// An ssh URL needs a port after the host's colon, which may close an IPv6 address; a colon later in
// the path is not the host's (2b8be61e5).
func TestSSHMissingPort(t *testing.T) {
	for url, want := range map[string]bool{
		"ssh://git@example.com:22/path": false, "ssh://git@example.com:22": false, "ssh://git@example.com:": false,
		"ssh://git@example.com:path": true, "ssh://git@example.com:22x/p": true,
		"ssh://git@[::1]:22/p": false, "ssh://git@[::1]:p": true,
		"ssh://git@example.com/a:b": false, "ssh://git@example.com:22/a:b": false,
		"ssh://git@example.com:\n": false, "ssh://git@example.com:22\n": false, "ssh://git@example.com:22\nx": true,
	} {
		if got := sshMissingPort(url); got != want {
			t.Errorf("sshMissingPort(%q) = %v, want %v", url, got, want)
		}
	}
}
