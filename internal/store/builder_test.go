package store

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

// Both ways of writing a content file, an unnamed file where the kernel has them and a renamed temporary
// file elsewhere, leave it sealed, 0644 and shared.
// Pico reads the umask once, so the 077 case runs in a test process that sets it first.
func TestBuilderStoresSealedFiles(t *testing.T) {
	if os.Getenv("PICO_STORE_TEST_UMASK") == "" {
		t.Run("umask 077", func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestBuilderStoresSealedFiles$", "-test.count=1") // #nosec G204 G702 -- reruns this test binary.
			cmd.Env = append(os.Environ(), "PICO_STORE_TEST_UMASK=077")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
		})
	} else {
		syscall.Umask(0o077)
	}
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
