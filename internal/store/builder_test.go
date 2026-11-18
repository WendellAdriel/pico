package store

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

// Both ways of writing a content file, an unnamed file where the kernel has them and a renamed temporary
// file elsewhere, leave it sealed, 0644 and shared.
func TestBuilderStoresSealedFiles(t *testing.T) {
	ways := map[string]bool{"temporary file": true}
	if runtime.GOOS == "linux" {
		ways["unnamed file"] = false
	}
	for name, temporary := range ways {
		t.Run(name, func(t *testing.T) {
			if temporary {
				noAnonymous.Store(true)
				t.Cleanup(func() { noAnonymous.Store(false) })
			}
			s := openStore(t)
			for range 2 {
				b := s.Builder()
				if err := b.File("src/a.php", false, strings.NewReader("<?php")); err != nil {
					t.Fatal(err)
				}
				if _, err := b.Finish(""); err != nil {
					t.Fatal(err)
				}
			}
			if n := storedFiles(t, s); n != 1 {
				t.Fatalf("the store holds %d files, want 1", n)
			}
			b := s.Builder()
			if err := b.File("a", false, strings.NewReader("<?php")); err != nil {
				t.Fatal(err)
			}
			entry, err := b.Finish("")
			if err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(s.filePath(entry.Files[0].SHA256))
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o644 || !info.ModTime().Equal(sealTime(entry.Files[0].SHA256)) {
				t.Fatalf("stored file mode %v, mtime %v", info.Mode(), info.ModTime())
			}
			if leftovers, _ := os.ReadDir(s.Root() + "/tmp"); len(leftovers) != 0 {
				t.Fatalf("tmp/ holds %d leftovers", len(leftovers))
			}
		})
	}
}
