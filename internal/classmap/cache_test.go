package classmap

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// A saved cache answers for unchanged files on the next run, keeps only the entries that run used, and
// never serves a stale answer for changed contents.
func TestCacheReusesUnchangedFiles(t *testing.T) {
	dir := t.TempDir()
	file, cachePath := filepath.Join(dir, "A.php"), filepath.Join(dir, "cache.json")
	write := func(content string) {
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	scan := func() (*Cache, []string) {
		cache := OpenCache(cachePath)
		classes, err := cache.findClasses(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := cache.Save(); err != nil {
			t.Fatal(err)
		}
		return cache, classes
	}

	write("<?php class First {}")
	if _, classes := scan(); !slices.Equal(classes, []string{"First"}) {
		t.Fatalf("first scan found %q", classes)
	}
	if cache, classes := scan(); cache.changed || !slices.Equal(classes, []string{"First"}) {
		t.Fatalf("second scan parsed again (%v) or found %q", cache.changed, classes)
	}
	write("<?php class Second {}")
	if _, classes := scan(); !slices.Equal(classes, []string{"Second"}) {
		t.Fatalf("changed file gave %q", classes)
	}
	if known := OpenCache(cachePath).known; len(known) != 1 {
		t.Fatalf("cache kept %d entries, want only the current one", len(known))
	}
	// Symfony declares a class named "\xA9", which is not valid UTF-8.
	write("<?php class \xA9 {}")
	scan()
	if _, classes := scan(); !slices.Equal(classes, []string{"\xA9"}) {
		t.Fatalf("cached class name is %q", classes)
	}
}
