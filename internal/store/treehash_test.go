package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTreeHashDependsOnPathsAndContentOnly(t *testing.T) {
	write := func(root string, files map[string]string) string {
		for name, content := range files {
			path := filepath.Join(root, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		h, err := TreeHash(root)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	files := map[string]string{"composer.json": "{}", "src/A.php": "<?php", "bin/tool": "#!/usr/bin/env php"}
	a, b := write(t.TempDir(), files), write(t.TempDir(), files)
	if a != b {
		t.Fatal("the same files in two places hash differently")
	}
	dir := t.TempDir()
	write(dir, files)
	if err := os.Chmod(filepath.Join(dir, "bin", "tool"), 0o755); err != nil {
		t.Fatal(err)
	}
	if h, _ := TreeHash(dir); h != a {
		t.Error("a mode change altered the hash")
	}
	if write(t.TempDir(), map[string]string{"composer.json": "{}", "src/B.php": "<?php", "bin/tool": "#!/usr/bin/env php"}) == a {
		t.Error("a renamed file kept the hash")
	}
	if write(t.TempDir(), map[string]string{"composer.json": "{ }", "src/A.php": "<?php", "bin/tool": "#!/usr/bin/env php"}) == a {
		t.Error("changed content kept the hash")
	}

	// A link to "x y" named "z" must not hash like a link to "x" named "y z".
	links := func(target, name string) string {
		root := t.TempDir()
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Skip("symlinks unavailable:", err)
		}
		h, err := TreeHash(root)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	if links("x y", "z") == links("x", "y z") {
		t.Error("two different links hash the same")
	}
}
