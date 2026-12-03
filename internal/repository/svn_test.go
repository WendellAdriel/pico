package repository

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/WendellAdriel/pico/internal/testvcs"
)

func svnIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), args[0], args[1:]...) // #nosec G204 -- fixed svn commands in tests.
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
}

// svnCommit replaces composer.json in the working copy folder, or removes it when content is empty,
// and commits.
func svnCommit(t *testing.T, wc, folder, content string) {
	t.Helper()
	path := filepath.Join(wc, folder, "composer.json")
	_, statErr := os.Stat(path)
	switch {
	case content == "" && statErr == nil:
		svnIn(t, wc, "svn", "rm", "-q", path)
	case content != "":
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if statErr != nil {
			svnIn(t, wc, "svn", "add", "-q", path)
		}
	}
	svnIn(t, wc, "svn", "commit", "-q", "-m", "change")
}

// buildSvnFixture makes a repository with trunk, branches and tags, and one with a custom layout.
func buildSvnFixture(t *testing.T, base string) (standard, custom string) {
	t.Helper()
	standard = filepath.Join(base, "svn", "lib")
	custom = filepath.Join(base, "svn", "custom")
	if err := os.MkdirAll(filepath.Join(base, "svn"), 0o750); err != nil {
		t.Fatal(err)
	}
	for _, repo := range []string{standard, custom} {
		svnIn(t, base, "svnadmin", "create", repo)
	}
	url := "file://" + standard
	svnIn(t, base, "svn", "mkdir", "-q", "-m", "layout", url+"/trunk", url+"/branches", url+"/tags")
	wc := filepath.Join(base, "wc")
	svnIn(t, base, "svn", "checkout", "-q", url, wc)
	svnCommit(t, wc, "trunk", `{"name":"acme/svn-lib","description":"v1"}`)
	svnIn(t, wc, "svn", "copy", "-q", "-m", "tag", url+"/trunk", url+"/tags/1.0.0")
	svnIn(t, wc, "svn", "update", "-q")
	svnCommit(t, wc, "trunk", `{"name":"acme/svn-lib","description":"v2"}`)
	svnIn(t, wc, "svn", "copy", "-q", "-m", "tag", url+"/trunk", url+"/tags/2.0.0")
	svnIn(t, wc, "svn", "copy", "-q", "-m", "tag", url+"/trunk", url+"/tags/not-a-version")
	svnIn(t, wc, "svn", "copy", "-q", "-m", "branch", url+"/trunk", url+"/branches/1.x")
	svnIn(t, wc, "svn", "copy", "-q", "-m", "branch", url+"/trunk", url+"/branches/-evil")
	svnIn(t, wc, "svn", "update", "-q")
	svnCommit(t, wc, "branches/1.x", "")
	svnCommit(t, wc, "trunk", `{"name":"acme/svn-lib","description":"v3"}`)

	curl := "file://" + custom
	svnIn(t, base, "svn", "mkdir", "-q", "-m", "layout", curl+"/main", curl+"/releases", curl+"/main/pkg")
	cwc := filepath.Join(base, "cwc")
	svnIn(t, base, "svn", "checkout", "-q", curl, cwc)
	svnCommit(t, cwc, "main/pkg", `{"name":"acme/svn-custom"}`)
	svnIn(t, cwc, "svn", "copy", "-q", "-m", "tag", curl+"/main", curl+"/releases/3.0.0")
	return standard, custom
}

func TestSvnRepositoryMatchesComposer(t *testing.T) {
	testvcs.Require(t, "svn", "svnadmin")
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	standard, custom := buildSvnFixture(t, base)
	repos := []string{
		`{"type":"vcs","url":` + jsonString("file://"+standard) + `}`,
		`{"type":"svn","url":` + jsonString(standard) + `}`,
		`{"type":"svn","url":` + jsonString("file://"+standard+"/trunk") + `}`,
		`{"type":"svn","url":` + jsonString("file://"+standard) + `,"tags-path":false}`,
		`{"type":"svn","url":` + jsonString("file://"+custom) + `,"trunk-path":"main","branches-path":false,"tags-path":"releases","package-path":"pkg"}`,
		`{"type":"svn","url":` + jsonString("file://"+base+"/missing") + `}`,
		`{"type":"svn","url":"svn://svn.example.invalid/repo"}`,
	}
	environ := append(os.Environ(), "LANG=C", "LC_ALL=C")
	compareVCS(t, repos, environ, func(prefix string) map[string]any {
		return map[string]any{"home": filepath.Join(base, prefix+"home"), "cache-vcs-dir": filepath.Join(base, prefix+"vcs"),
			"cache-repo-dir": filepath.Join(base, prefix+"repo")}
	})
}
