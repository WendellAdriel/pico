package repository

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/WendellAdriel/pico/internal/testvcs"
)

// hgEnv keeps the user's Mercurial configuration out of fixture and reader commands.
func hgEnv(home string) []string {
	return append(os.Environ(), "HOME="+home, "HGRCPATH=", "HGPLAIN=1", "HGUSER=t <t@example.com>", "LC_ALL=C")
}

// buildHgFixture makes a repository with tags, a named branch, bookmarks and a dash-prefixed bookmark.
func buildHgFixture(t *testing.T, dir string, environ []string) {
	t.Helper()
	hg := func(args ...string) {
		t.Helper()
		runIn(t, dir, environ, append([]string{"hg"}, args...)...)
	}
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "composer.json"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	hg("init")
	write(`{"name":"acme/hg-lib","description":"v1"}`)
	hg("commit", "-q", "-A", "-m", "one", "-d", "2024-01-01 00:00 +0000")
	hg("tag", "-d", "2024-01-02 00:00 +0000", "1.0.0")
	write(`{"name":"acme/hg-lib","description":"v2"}`)
	hg("commit", "-q", "-m", "two", "-d", "2024-01-03 00:00 +0200")
	hg("tag", "-d", "2024-01-04 00:00 +0000", "2.0.0")
	hg("bookmark", "feature")
	hg("bookmark", "--", "-evil")
	hg("branch", "-q", "1.x")
	write(`{"name":"acme/hg-lib","description":"branch"}`)
	hg("commit", "-q", "-m", "branch", "-d", "2024-01-05 00:00 +0000")
	hg("bookmark", "2.x")
	hg("update", "-q", "default")
	write(`{"name":"acme/hg-lib","description":"v3"}`)
	hg("commit", "-q", "-m", "three", "-d", "2024-01-06 00:00 +0000")
}

func TestHgRepositoryMatchesComposer(t *testing.T) {
	testvcs.Require(t, "hg")
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	environ := hgEnv(filepath.Join(base, "home"))
	local := filepath.Join(base, "hg", "lib")
	buildHgFixture(t, local, environ)
	repos := []string{
		`{"type":"vcs","url":` + jsonString(local) + `}`,
		`{"type":"hg","url":` + jsonString(local) + `}`,
		`{"type":"hg","url":` + jsonString(local) + `,"only-branches":["1.x"]}`,
		`{"type":"hg","url":` + jsonString("file://"+local) + `}`,
		`{"type":"hg","url":` + jsonString(base+"/missing") + `}`,
	}
	compareVCS(t, repos, environ, func(prefix string) map[string]any {
		return map[string]any{"home": filepath.Join(base, prefix+"home"), "cache-vcs-dir": filepath.Join(base, prefix+"vcs"),
			"cache-repo-dir": filepath.Join(base, prefix+"repo")}
	})
}

func runIn(t *testing.T, dir string, environ []string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), args[0], args[1:]...) // #nosec G204 -- fixed VCS commands in tests.
	cmd.Dir, cmd.Env = dir, environ
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
}
