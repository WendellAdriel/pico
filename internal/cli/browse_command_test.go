package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Upstream ef70e6e96: only web URLs reach the system opener, as it may execute other kinds.
func TestBrowseOpensOnlyWebURLs(t *testing.T) {
	for _, c := range []struct {
		homepage string
		shown    bool
	}{
		{"file:///srv/example", false},
		{"ftp://example.org/app", false},
		{"HTTPS://example.org/app", true},
	} {
		t.Run(c.homepage, func(t *testing.T) {
			dir := t.TempDir()
			manifest := `{"name": "acme/app", "homepage": "` + c.homepage + `"}`
			if err := os.WriteFile(filepath.Join(dir, "composer.json"), []byte(manifest), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Chdir(dir)
			r := runApp(t, []string{"browse", "-s", "-H"}, inDir(dir))
			if c.shown {
				if r.code != 0 || strings.TrimSpace(r.stdout) != c.homepage {
					t.Fatalf("code %d, stdout %q\n%s", r.code, r.stdout, r.stderr)
				}
				return
			}
			if r.code != 1 || r.stdout != "" || !strings.Contains(r.stderr, "Invalid or missing homepage for acme/app") {
				t.Fatalf("code %d, stdout %q\n%s", r.code, r.stdout, r.stderr)
			}
		})
	}
}
