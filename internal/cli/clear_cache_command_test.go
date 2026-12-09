package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// cacheHome fills a cache directory with the three caches Composer keeps and returns it.
func cacheHome(t *testing.T) string {
	t.Helper()
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(tmp, "cache")
	for _, file := range []string{"repo/https---repo.packagist.org/p2-acme-lib.json", "files/acme/lib/abc.zip", "vcs/https---github.com-acme-lib.git/HEAD", "other.txt"} {
		writeFile(t, filepath.Join(dir, file), []byte(strings.Repeat("x", 2048)))
	}
	return dir
}

// clear-cache prints Composer's lines when piped and empties every cache, leaving the store alone.
func TestClearCacheMatchesComposer(t *testing.T) {
	cacheDir := cacheHome(t)
	store := filepath.Join(t.TempDir(), "store")
	writeFile(t, filepath.Join(store, "kept"), []byte("x"))
	r := runApp(t, []string{"clear-cache"}, inDir(t.TempDir()), withEnv("COMPOSER_CACHE_DIR", cacheDir), withEnv("PICO_STORE_DIR", store))
	want := "Clearing cache (cache-vcs-dir): " + cacheDir + "/vcs\n" +
		"Clearing cache (cache-repo-dir): " + cacheDir + "/repo\n" +
		"Clearing cache (cache-files-dir): " + cacheDir + "/files\n" +
		"Clearing cache (cache-dir): " + cacheDir + "\n" +
		"All caches cleared.\n"
	if r.code != 0 || r.stderr != want {
		t.Fatalf("code %d, stderr:\n%s\nwant:\n%s", r.code, r.stderr, want)
	}
	if entries, _ := os.ReadDir(cacheDir); len(entries) != 0 {
		t.Errorf("cache left %d entries", len(entries))
	}
	if _, err := os.Stat(filepath.Join(store, "kept")); err != nil {
		t.Errorf("the store must be kept: %v", err)
	}
}

// --gc skips cache-dir itself, as Composer does, and only removes expired files.
func TestClearCacheGarbageCollects(t *testing.T) {
	cacheDir := cacheHome(t)
	old := time.Now().Add(-365 * 24 * time.Hour)
	stale := filepath.Join(cacheDir, "files/acme/lib/abc.zip")
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	r := runApp(t, []string{"cc", "--gc"}, inDir(t.TempDir()), withEnv("COMPOSER_CACHE_DIR", cacheDir))
	want := "Garbage-collecting cache (cache-vcs-dir): " + cacheDir + "/vcs\n" +
		"Garbage-collecting cache (cache-repo-dir): " + cacheDir + "/repo\n" +
		"Garbage-collecting cache (cache-files-dir): " + cacheDir + "/files\n" +
		"All caches garbage-collected.\n"
	if r.code != 0 || r.stderr != want {
		t.Fatalf("code %d, stderr:\n%s\nwant:\n%s", r.code, r.stderr, want)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("expired file kept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, "other.txt")); err != nil {
		t.Errorf("--gc must not clear cache-dir: %v", err)
	}
}

// On a color terminal clear-cache draws a Caches panel with the space each cache freed, in the store's decimal
// units, and says the store was kept.
func TestClearCacheDrawsTheCaches(t *testing.T) {
	cacheDir := cacheHome(t)
	missing := filepath.Join(t.TempDir(), "none")
	r := runApp(t, []string{"clear-cache"}, inDir(t.TempDir()), withTerminals(), withOneStream(), withEnv("TERM", "xterm-256color"),
		withEnv("COMPOSER_CACHE_DIR", cacheDir), withEnv("COMPOSER_CACHE_VCS_DIR", missing))
	got := ansi.Strip(r.stdout)
	for _, want := range []string{"pico  clear-cache", "Caches", "   vcs    not created", "✓  repo   2.05 KB", "✓  files  2.05 KB", "✓  other  4.11 KB",
		"✓ 3 caches cleared  ·  8.21 KB freed", "The package store was kept"} {
		if r.code != 0 || !strings.Contains(got, want) {
			t.Errorf("code %d, want %q in:\n%s", r.code, want, got)
		}
	}
	if strings.Contains(got, "Clearing cache") {
		t.Errorf("Composer's lines must not print on a color terminal:\n%s", got)
	}
}

// On a color terminal --gc says what each cache loses, from the cache-ttl settings and the size limit.
func TestClearCacheDrawsTheGarbageCollectionRules(t *testing.T) {
	r := runApp(t, []string{"cc", "--gc"}, inDir(t.TempDir()), withTerminals(), withOneStream(), withEnv("TERM", "xterm-256color"),
		withEnv("COMPOSER_CACHE_DIR", cacheHome(t)), withEnv("COLUMNS", "200"))
	got := ansi.Strip(r.stdout)
	for _, want := range []string{"pico  cc  ", " · garbage collection", "✓  vcs    0 B  unused for 6 months", "✓  repo   0 B  entries older than 6 months",
		"✓  files  0 B  older than 6 months, or over the 315 MB limit", "✓ 3 caches garbage-collected"} {
		if r.code != 0 || !strings.Contains(got, want) {
			t.Errorf("code %d, want %q in:\n%s", r.code, want, got)
		}
	}
}
