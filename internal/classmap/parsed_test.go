package classmap

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Classes parsed while a package was unpacked answer the scan without a read, and only the ones the
// scan used join the shared table.
func TestAdoptedClassesNeedNoRead(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "A.php")
	content := []byte("<?php class A {}")
	if err := os.WriteFile(file, content, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	unused := sha256.Sum256([]byte("<?php class Unused {}"))
	parsed := NewParsed()
	parsed.Inspect(hex.EncodeToString(sum[:]), content)
	parsed.Inspect(hex.EncodeToString(unused[:]), []byte("<?php class Unused {}"))

	shared := filepath.Join(dir, "classes.cache")
	cache := OpenCache(filepath.Join(dir, "cache"))
	cache.Share(shared)
	cache.Know(file, hex.EncodeToString(sum[:]))
	cache.Adopt(parsed)
	classes, err := cache.findClasses(file)
	if err != nil {
		t.Fatal(err)
	}
	if cache.reads != 0 || !slices.Equal(classes, []string{"A"}) {
		t.Fatalf("scan read %d files and found %q", cache.reads, classes)
	}
	if err := cache.Save(); err != nil {
		t.Fatal(err)
	}
	table := readTable(shared)
	if len(table) != 1 || !slices.Equal(table[sum], []string{"A"}) {
		t.Fatalf("shared table holds %v", table)
	}
}

// Folders parsed ahead of the scan answer for their files by content, leaving out the skipped folder.
func TestInspectFoldersSkipsTheVendorFolder(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{"app/A.php": "<?php class A {}", "app/notes.txt": "class Text {}", "vendor/B.php": "<?php class B {}"}
	sums := map[string]digest{}
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		sums[name] = sha256.Sum256([]byte(content))
	}
	parsed := NewParsed()
	parsed.InspectFolders([]string{filepath.Join(dir, "app"), dir}, filepath.Join(dir, "vendor"))
	if got := parsed.table[sums["app/A.php"]]; !slices.Equal(got, []string{"A"}) {
		t.Errorf("app/A.php gave %q", got)
	}
	if len(parsed.table) != 1 {
		t.Errorf("parsed %d files, want only app/A.php", len(parsed.table))
	}
}
