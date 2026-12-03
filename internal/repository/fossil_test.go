package repository

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/WendellAdriel/pico/internal/testvcs"
)

// buildFossilFixture makes a repository file with tags and a branch, and a checkout of it.
func buildFossilFixture(t *testing.T, base string, environ []string) (repo, checkout string) {
	t.Helper()
	repo = filepath.Join(base, "fossil", "lib.fossil")
	checkout = filepath.Join(base, "fossil", "checkout")
	if err := os.MkdirAll(checkout, 0o750); err != nil {
		t.Fatal(err)
	}
	fossil := func(args ...string) {
		t.Helper()
		runIn(t, checkout, environ, append([]string{"fossil"}, args...)...)
	}
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(checkout, "composer.json"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runIn(t, base, environ, "fossil", "init", repo)
	fossil("open", repo)
	write(`{"name":"acme/fossil-lib","description":"v1"}`)
	fossil("add", "composer.json")
	fossil("commit", "-m", "one", "--no-warnings")
	fossil("tag", "add", "1.0.0", "trunk")
	fossil("branch", "new", "1.x", "trunk")
	write(`{"name":"acme/fossil-lib","description":"version two"}`)
	fossil("commit", "-m", "two", "--no-warnings")
	fossil("tag", "add", "2.0.0", "trunk")
	return repo, checkout
}

func TestFossilRepositoryMatchesComposer(t *testing.T) {
	testvcs.Require(t, "fossil")
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	environ := append(os.Environ(), "HOME="+filepath.Join(base, "home"), "USER=t", "LC_ALL=C")
	repo, checkout := buildFossilFixture(t, base, environ)
	repos := []string{
		`{"type":"vcs","url":` + jsonString(checkout) + `}`,
		`{"type":"fossil","url":` + jsonString(checkout) + `}`,
		`{"type":"vcs","url":` + jsonString(repo) + `}`,
		`{"type":"fossil","url":` + jsonString(base+"/missing.fossil") + `}`,
	}
	compareVCS(t, repos, environ, func(prefix string) map[string]any {
		return map[string]any{"home": filepath.Join(base, prefix+"home"), "cache-vcs-dir": filepath.Join(base, prefix+"vcs"),
			"cache-repo-dir": filepath.Join(base, prefix+"repo")}
	})
}
