package classmap

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// settle waits out the window in which a file's timestamps cannot be trusted to show another change.
func settle() { time.Sleep(50 * time.Millisecond) }

// A saved cache answers for unchanged files on the next run without reading them, keeps only the
// entries that run used, and never serves a stale answer for changed contents.
func TestCacheReusesUnchangedFiles(t *testing.T) {
	dir := t.TempDir()
	file, cachePath := filepath.Join(dir, "A.php"), filepath.Join(dir, "cache")
	write := func(content string) {
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		settle()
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
	if cache, classes := scan(); cache.reads != 0 || !slices.Equal(classes, []string{"First"}) {
		t.Fatalf("second scan read %d files or found %q", cache.reads, classes)
	}
	write("<?php class Second {}")
	if _, classes := scan(); !slices.Equal(classes, []string{"Second"}) {
		t.Fatalf("changed file gave %q", classes)
	}
	reopened := OpenCache(cachePath)
	reopened.loadTable()
	if len(reopened.known) != 1 {
		t.Fatalf("cache kept %d entries, want only the current one", len(reopened.known))
	}
	// Symfony declares a class named "\xA9", which is not valid UTF-8.
	write("<?php class \xA9 {}")
	scan()
	if _, classes := scan(); !slices.Equal(classes, []string{"\xA9"}) {
		t.Fatalf("cached class name is %q", classes)
	}
}

// A file changed just before the scan could change again without its timestamps moving, so the next run
// reads it again.
func TestCacheRereadsRecentlyChangedFiles(t *testing.T) {
	dir := t.TempDir()
	file, cachePath := filepath.Join(dir, "A.php"), filepath.Join(dir, "cache")
	if err := os.WriteFile(file, []byte("<?php class First {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		cache := OpenCache(cachePath)
		// The scan starts right after the write, however long the test took to get here.
		cache.facts.since = info.ModTime().Add(time.Millisecond).UnixNano()
		if _, err := cache.findClasses(file); err != nil {
			t.Fatal(err)
		}
		if cache.reads != 1 {
			t.Fatalf("read %d files, want the recent file read again", cache.reads)
		}
		if err := cache.Save(); err != nil {
			t.Fatal(err)
		}
	}
}

// A result saved while its files were too new to trust their timestamps is checked by content on the
// next run, which saves their states so later runs only stat them.
func TestReuseSavesStatesCheckedByContent(t *testing.T) {
	dir := t.TempDir()
	file, cachePath := filepath.Join(dir, "A.php"), filepath.Join(dir, "cache")
	if err := os.WriteFile(file, []byte("<?php class A {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	cache := OpenCache(cachePath)
	// The scan starts right after the write, however long the test took to get here.
	cache.facts.since = info.ModTime().Add(time.Millisecond).UnixNano()
	if _, err := cache.findClasses(file); err != nil {
		t.Fatal(err)
	}
	cache.Remember(&Result{Key: "k", Outputs: map[string]digest{}})
	if err := cache.Save(); err != nil {
		t.Fatal(err)
	}
	sigs := func() []string {
		var sigs []string
		for _, fact := range OpenCache(cachePath).saved.facts {
			sigs = append(sigs, fact.sig)
		}
		return sigs
	}
	if got := sigs(); !slices.Equal(got, []string{""}) {
		t.Fatalf("a fresh file was saved with state %q", got)
	}
	settle()
	reused := OpenCache(cachePath)
	if _, ok := reused.Reuse("k"); !ok {
		t.Fatal("the result was not reused")
	}
	if err := reused.Save(); err != nil {
		t.Fatal(err)
	}
	if got := sigs(); len(got) != 1 || got[0] == "" {
		t.Fatalf("the reuse saved state %q", got)
	}
}

// A file the install wrote and parsed before the scan started is saved with its stat state, so the next
// run stats it instead of reading it.
func TestKnownFilesAreSavedWithTheirState(t *testing.T) {
	dir := t.TempDir()
	file, cachePath := filepath.Join(dir, "A.php"), filepath.Join(dir, "cache")
	content := []byte("<?php class A {}")
	if err := os.WriteFile(file, content, 0o644); err != nil {
		t.Fatal(err)
	}
	settle()
	sum := sha256.Sum256(content)
	parsed := NewParsed()
	parsed.Inspect(hex.EncodeToString(sum[:]), content)
	cache := OpenCache(cachePath)
	cache.Know(file, hex.EncodeToString(sum[:]))
	cache.Adopt(parsed)
	if _, err := cache.findClasses(file); err != nil {
		t.Fatal(err)
	}
	cache.Remember(&Result{Key: "k", Outputs: map[string]digest{}})
	if err := cache.Save(); err != nil {
		t.Fatal(err)
	}
	facts := OpenCache(cachePath).saved.facts
	if len(facts) != 1 || facts[0].sig == "" {
		t.Fatalf("the known file was saved as %+v, want its stat state", facts)
	}
}

// A cache opened before the install wrote its files trusts their timestamps once Begin marks the scan's start.
func TestBeginRestartsTheTrustWindow(t *testing.T) {
	dir := t.TempDir()
	file, cachePath := filepath.Join(dir, "A.php"), filepath.Join(dir, "cache")
	cache := OpenCache(cachePath)
	if err := os.WriteFile(file, []byte("<?php class A {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	settle()
	cache.Begin()
	if _, err := cache.findClasses(file); err != nil {
		t.Fatal(err)
	}
	cache.Remember(&Result{Key: "k", Outputs: map[string]digest{}})
	if err := cache.Save(); err != nil {
		t.Fatal(err)
	}
	facts := OpenCache(cachePath).saved.facts
	if len(facts) != 1 || facts[0].sig == "" {
		t.Fatalf("the file was saved as %+v, want its stat state", facts)
	}
}

// A saved result is unchanged while its key matches and every file it read keeps its stat state.
func TestUnchangedChecksKeyAndFiles(t *testing.T) {
	dir := t.TempDir()
	file, cachePath := filepath.Join(dir, "A.php"), filepath.Join(dir, "cache")
	if err := os.WriteFile(file, []byte("<?php class A {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	settle()
	cache := OpenCache(cachePath)
	if _, err := cache.findClasses(file); err != nil {
		t.Fatal(err)
	}
	cache.Remember(&Result{Key: "k", Outputs: map[string]digest{}})
	if err := cache.Save(); err != nil {
		t.Fatal(err)
	}
	if got := cache.Key(); got != "k" {
		t.Errorf("Key is %q", got)
	}
	if !OpenCache(cachePath).Unchanged("k") || OpenCache(cachePath).Unchanged("other") {
		t.Fatal("Unchanged does not follow the key")
	}
	if err := os.WriteFile(file, []byte("<?php class B {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if OpenCache(cachePath).Unchanged("k") {
		t.Error("a changed file left the result unchanged")
	}
}

// Opening a cache reads only its result. The class table is read on first use, and only from the file
// that was opened: a cache saved meanwhile by another run gives an empty table instead of a mismatched one.
func TestTableIsReadOnlyFromTheOpenedFile(t *testing.T) {
	dir := t.TempDir()
	file, cachePath := filepath.Join(dir, "A.php"), filepath.Join(dir, "cache")
	if err := os.WriteFile(file, []byte("<?php class First {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	settle()
	saved := OpenCache(cachePath)
	if _, err := saved.findClasses(file); err != nil {
		t.Fatal(err)
	}
	if err := saved.Save(); err != nil {
		t.Fatal(err)
	}

	unchanged := OpenCache(cachePath)
	unchanged.loadTable()
	if len(unchanged.known) != 1 {
		t.Fatalf("table has %d entries, want 1", len(unchanged.known))
	}
	replaced := OpenCache(cachePath)
	if err := os.WriteFile(cachePath+".new", []byte(cacheHeader+tableStart+"C\tnot-a-match\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(cachePath+".new", cachePath); err != nil {
		t.Fatal(err)
	}
	replaced.loadTable()
	if len(replaced.known) != 0 || len(replaced.files) != 0 {
		t.Fatalf("table read from a replaced file: %d classes, %d files", len(replaced.known), len(replaced.files))
	}
}
