package repository

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

// Reading a checkout's HEAD must not fetch missing objects from a promisor remote (upstream e12931328).
func TestPathReferenceNeverFetchesFromAPromisorRemote(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	repo, marker := filepath.Join(root, "repo"), filepath.Join(root, "marker")
	git := filepath.Join(repo, ".git")
	for _, dir := range []string{"objects", "refs/heads"} {
		if err := os.MkdirAll(filepath.Join(git, dir), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	// The branch points at an object the checkout lacks; asking the remote for it creates marker.
	files := map[string]string{
		filepath.Join(repo, "composer.json"):  `{"name": "test/path-partial", "version": "1.0.0"}`,
		filepath.Join(git, "HEAD"):            "ref: refs/heads/main\n",
		filepath.Join(git, "refs/heads/main"): strings.Repeat("1", 40) + "\n",
		filepath.Join(git, "config"): "[core]\n\trepositoryformatversion = 1\n[extensions]\n\tpartialClone = origin\n" +
			"[remote \"origin\"]\n\turl = " + filepath.Join(root, "missing") + "\n\tpromisor = true\n\tuploadpack = touch " + marker + "\n",
	}
	for path, contents := range files {
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	config, err := phpjson.DecodeString(`{"type": "path", "url": "`+repo+`"}`, true)
	if err != nil {
		t.Fatal(err)
	}
	environ := append(os.Environ(), "GIT_CEILING_DIRECTORIES="+root, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	r, err := NewPath(t.Context(), config.(*phpjson.Array), &quietIO{}, environ)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Packages(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("reading the path repository fetched from the promisor remote")
	}
}
