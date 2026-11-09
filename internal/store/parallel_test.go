package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMaterializeParallelMakesTheSameTree(t *testing.T) {
	src := t.TempDir()
	for i := range 50 {
		path := filepath.Join(src, "pkg", string(rune('a'+i%5)), "deep", "file"+string(rune('a'+i%26))+".php")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(path), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("pkg", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []Mode{Copy, KernelCopy} {
		serial, parallel := filepath.Join(t.TempDir(), "s"), filepath.Join(t.TempDir(), "p")
		if err := Materialize(src, serial, mode); err != nil {
			t.Fatal(err)
		}
		if err := MaterializeParallel(src, parallel, mode, 8); err != nil {
			t.Fatal(err)
		}
		if a, b := listing(t, serial), listing(t, parallel); a != b {
			t.Errorf("%s: parallel tree differs\n%s\n---\n%s", mode, a, b)
		}
	}
}

func listing(t *testing.T, root string) string {
	t.Helper()
	var out string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		data := ""
		if info.Mode().IsRegular() {
			b, err := os.ReadFile(path) // #nosec G122 -- reads a test tree.
			if err != nil {
				return err
			}
			data = string(b)
		}
		out += rel + " " + info.Mode().String() + " " + data + "\n"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestMaterializeParallelRejectsZeroWorkers(t *testing.T) {
	if err := MaterializeParallel(t.TempDir(), filepath.Join(t.TempDir(), "p"), Copy, 0); err == nil {
		t.Error("zero workers was accepted")
	}
}
