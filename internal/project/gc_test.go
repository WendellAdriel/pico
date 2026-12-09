package project

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/WendellAdriel/pico/internal/cache"
	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/download"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Building the installers is where Composer's FileDownloader runs the files-cache GC; once the roll picks
// it, files past cache-files-ttl go, then the least recently used until the cache fits cache-files-maxsize.
func TestCreatingInstallersCollectsTheFilesCache(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	files := filepath.Join(home, "cache", "files", "acme")
	if err := os.MkdirAll(files, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for name, age := range map[string]time.Duration{"expired.zip": 365 * 24 * time.Hour, "older.zip": 2 * time.Hour, "newer.zip": time.Hour} {
		path := filepath.Join(files, name)
		if err := os.WriteFile(path, []byte("0123456789"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	manifest := `{"name": "acme/app", "version": "1.0.0", "config": {"cache-files-ttl": 86400, "cache-files-maxsize": 15}}`
	if err := os.WriteFile(filepath.Join(dir, "composer.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"COMPOSER_HOME": home, "COMPOSER_CACHE_DIR": filepath.Join(home, "cache"), "PICO_STORE_DIR": filepath.Join(home, "store"), "HOME": home}
	getenv := func(key string) (string, bool) { v, ok := env[key]; return v, ok }
	out := &ui.IO{Out: io.Discard, Err: io.Discard}
	loaded, err := (&composerconfig.Factory{Env: getenv, Environ: func() []string { return nil }, IO: out}).LoadProject(filepath.Join(dir, "composer.json"), dir, true)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Load(loaded, Options{Ctx: context.Background(), IO: out, Getenv: getenv, Command: "install"})
	if err != nil {
		t.Fatal(err)
	}
	collected := false
	collectGarbage = func(files *cache.Cache, out download.Output, ttl time.Duration, maxSize int64, getenv func(string) (string, bool)) bool {
		collected = true
		return files.GC(ttl, maxSize) // the roll picked this run.
	}
	t.Cleanup(func() { collectGarbage = download.CollectGarbage })
	if _, err := p.CreateInstallers(); err != nil {
		t.Fatal(err)
	}
	if !collected {
		t.Fatal("building the installers did not run the files-cache GC")
	}
	for name, kept := range map[string]bool{"expired.zip": false, "older.zip": false, "newer.zip": true} {
		if _, err := os.Stat(filepath.Join(files, name)); (err == nil) != kept {
			t.Errorf("%s: kept %v, want %v", name, err == nil, kept)
		}
	}
}
