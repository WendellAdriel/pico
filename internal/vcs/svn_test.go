package vcs

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testvcs"
	"github.com/WendellAdriel/pico/internal/transport"
)

func svnEnv(t *testing.T, io *scriptedIO, config string) *Env {
	t.Helper()
	cfg := composerconfig.New(func(string) (string, bool) { return "", false }, false, t.TempDir())
	values, err := phpjson.DecodeString(`{"config":{"secure-http":false`+config+`}}`, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Merge(values.(*phpjson.Array), "test"); err != nil {
		t.Fatal(err)
	}
	lookup := func(string) (string, bool) { return "", false }
	settings, err := transport.SettingsFrom(cfg, lookup)
	if err != nil {
		t.Fatal(err)
	}
	dl, err := transport.New(settings, transport.NewAuth(cfg, io, nil), io, transport.NewProxies(func(string) string { return "" }))
	if err != nil {
		t.Fatal(err)
	}
	return &Env{IO: io, Config: cfg, Downloader: dl, Environ: append(os.Environ(), "HOME="+t.TempDir(), "LC_ALL=C")}
}

// The cases of Composer's SvnTest: credentials come from http-basic for the host, else from the URL.
func TestSvnCommandCarriesCredentials(t *testing.T) {
	basic := `,"http-basic":{"svn.apache.org":{"username":"foo","password":"bar"}}`
	for _, tc := range []struct {
		url, config string
		noCache     bool
		want        []string
	}{
		{url: "http://till:test@svn.example.org/", want: []string{"--username", "till", "--password", "test"}}, //nolint:gosec // SvnTest's URL credentials.
		{url: "http://svn.apache.org/"},
		{url: "svn://johndoe@example.org", want: []string{"--username", "johndoe", "--password", ""}},
		{url: "http://svn.apache.org", config: basic, want: []string{"--username", "foo", "--password", "bar"}},
		{url: "http://svn.apache.org", config: basic, noCache: true, want: []string{"--no-auth-cache", "--username", "foo", "--password", "bar"}},
		{url: "http://till:test@svn.example.org/", config: basic, want: []string{"--username", "till", "--password", "test"}}, //nolint:gosec // SvnTest's URL credentials.
	} {
		svn := NewSvn(svnEnv(t, &scriptedIO{}, tc.config), tc.url)
		svn.SetCacheCredentials(!tc.noCache)
		got, err := svn.command(t.Context(), []string{"svn", "ls"}, tc.url, "")
		if err != nil {
			t.Fatal(err)
		}
		want := append(append([]string{"svn", "ls", "--non-interactive"}, tc.want...), "--", tc.url)
		if !slices.Equal(got, want) {
			t.Errorf("%s %s: got %q, want %q", tc.url, tc.config, got, want)
		}
	}
}

func runSvn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), args[0], args[1:]...) // #nosec G204 -- svn with test arguments.
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return string(out)
}

// svnUpstream is a repository whose trunk has a.php at revision 2 and changed at revision 3.
func svnUpstream(t *testing.T) string {
	t.Helper()
	testvcs.Require(t, "svn", "svnadmin")
	repo := filepath.Join(t.TempDir(), "repo")
	runSvn(t, "", "svnadmin", "create", repo)
	url := "file://" + repo
	runSvn(t, "", "svn", "mkdir", "-q", "-m", "layout", url+"/trunk")
	wc := filepath.Join(t.TempDir(), "wc")
	runSvn(t, "", "svn", "checkout", "-q", url+"/trunk", wc)
	writeRepoFile(t, filepath.Join(wc, "a.php"), "one")
	runSvn(t, wc, "svn", "add", "-q", "a.php")
	runSvn(t, wc, "svn", "commit", "-q", "-m", "first")
	writeRepoFile(t, filepath.Join(wc, "a.php"), "two")
	runSvn(t, wc, "svn", "commit", "-q", "-m", "second <change>")
	return url
}

func svnPackage(url, reference string) SourcePackage {
	return SourcePackage{Name: "acme/lib", PrettyName: "acme/lib", PrettyVersion: "dev-trunk", FullPrettyVersion: "dev-trunk " + reference,
		URLs: []string{url}, SourceURL: url, Reference: reference}
}

func TestSvnInstallUpdateAndLocalChanges(t *testing.T) {
	url := svnUpstream(t)
	io := &scriptedIO{}
	d := NewSvnDownloader(svnEnv(t, io, ""))
	path := filepath.Join(t.TempDir(), "lib")
	first, second := svnPackage(url, "trunk/@2"), svnPackage(url, "trunk/@3")
	if err := d.Download(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	if err := d.Prepare(t.Context(), "install", first, path); err != nil {
		t.Fatal(err)
	}
	if err := d.Install(t.Context(), first, path); err != nil {
		t.Fatal(err)
	}
	if content, _ := os.ReadFile(filepath.Join(path, "a.php")); string(content) != "one" {
		t.Fatalf("installed a.php = %q", content)
	}
	if err := d.Update(t.Context(), first, second, path); err != nil {
		t.Fatal(err)
	}
	if content, _ := os.ReadFile(filepath.Join(path, "a.php")); string(content) != "two" {
		t.Fatalf("updated a.php = %q", content)
	}
	for _, want := range []string{" Checking out trunk/@2", " Checking out trunk/@3", "    Pulling in changes:", `second \<change>`} {
		if !strings.Contains(io.out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, io.out.String())
		}
	}
	if changes, err := d.LocalChanges(t.Context(), path); err != nil || changes != "" {
		t.Fatalf("clean checkout: %q, %v", changes, err)
	}
	writeRepoFile(t, filepath.Join(path, "a.php"), "edited")
	changes, err := d.LocalChanges(t.Context(), path)
	if err != nil || !strings.Contains(changes, "a.php") {
		t.Fatalf("edited checkout: %q, %v", changes, err)
	}

	// Without a prompt the update stops; svn status ends in a newline, so Composer counts one file as
	// files. Then the answer "n" stops it, and "y" reverts the edit.
	if err := d.Prepare(t.Context(), "update", second, path); err == nil || err.Error() != "Source directory "+path+" has uncommitted changes." {
		t.Fatalf("non-interactive: %v", err)
	}
	io.interactive, io.answers = true, []string{"?", "v", "n"}
	if err := d.Prepare(t.Context(), "update", second, path); !errors.Is(err, ErrUpdateAborted) {
		t.Fatalf("answer n: %v", err)
	}
	for _, want := range []string{"    <error>acme/lib has modified files:</error>", "    y - discard changes and apply the update", "    <info>Discard changes [y,n,v,?]?</info> "} {
		if !strings.Contains(io.out.String(), want) {
			t.Errorf("prompt lacks %q:\n%s", want, io.out.String())
		}
	}
	io.answers = []string{"y"}
	if err := d.Prepare(t.Context(), "uninstall", second, path); err != nil {
		t.Fatal(err)
	}
	if content, _ := os.ReadFile(filepath.Join(path, "a.php")); string(content) != "two" {
		t.Fatalf("discarded a.php = %q", content)
	}
}

// discard-changes true reverts without asking, as Composer does when it cannot prompt.
func TestSvnDiscardChangesSetting(t *testing.T) {
	url := svnUpstream(t)
	d := NewSvnDownloader(svnEnv(t, &scriptedIO{}, `,"discard-changes":true`))
	path := filepath.Join(t.TempDir(), "lib")
	pkg := svnPackage(url, "trunk/@3")
	if err := d.Install(t.Context(), pkg, path); err != nil {
		t.Fatal(err)
	}
	writeRepoFile(t, filepath.Join(path, "a.php"), "edited")
	if err := d.Prepare(t.Context(), "update", pkg, path); err != nil {
		t.Fatal(err)
	}
	if content, _ := os.ReadFile(filepath.Join(path, "a.php")); string(content) != "two" {
		t.Fatalf("a.php = %q", content)
	}
}

// A reference starting with a dash never reaches svn (7d519e57e).
func TestSvnRejectsDashReferences(t *testing.T) {
	url := svnUpstream(t)
	d := NewSvnDownloader(svnEnv(t, &scriptedIO{}, ""))
	path := filepath.Join(t.TempDir(), "lib")
	want := "Invalid source reference detected. Reference must not start with a -, given: --force"
	if err := d.Install(t.Context(), svnPackage(url, "--force"), path); err == nil || err.Error() != want {
		t.Errorf("install: %v", err)
	}
	if err := d.Install(t.Context(), svnPackage(url, "trunk/@3"), path); err != nil {
		t.Fatal(err)
	}
	if err := d.Update(t.Context(), svnPackage(url, "trunk/@3"), svnPackage(url, "--force"), path); err == nil || err.Error() != want {
		t.Errorf("update: %v", err)
	}
}

// Without svn on PATH the download fails in Composer's words, and the error names the tool.
func TestSvnMissingTool(t *testing.T) {
	env := svnEnv(t, &scriptedIO{}, "")
	env.Environ = []string{"PATH=" + t.TempDir()}
	err := NewSvnDownloader(env).Download(t.Context(), svnPackage("svn://example.org/repo", "trunk/@1"))
	var missing *MissingToolError
	if !errors.As(err, &missing) || missing.Tool != "svn" || err.Error() != "svn was not found in your PATH, skipping source download" {
		t.Fatalf("got %v", err)
	}
	if card := missing.Card(); card.Title != "svn is not installed" {
		t.Errorf("card title %q", card.Title)
	}
}
