package archive

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func FuzzEntryName(f *testing.F) {
	for _, seed := range []string{"a/b", "../x", `a\..\..\x`, "/abs", "C:/x", "./a/./b/", "a\x00b"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, name string) {
		rel, err := newTree(t.TempDir(), DefaultLimits).clean(name)
		if err != nil {
			return
		}
		if strings.HasPrefix(rel, "/") || hasDrive(rel) || strings.Contains(rel, `\`) {
			t.Fatalf("clean(%q) = %q is not relative", name, rel)
		}
		for part := range strings.SplitSeq(rel, "/") {
			if part == ".." || part == "." || (part == "" && rel != "") {
				t.Fatalf("clean(%q) = %q has a %q part", name, rel, part)
			}
		}
	})
}

// fuzzExtract checks that no input, however malformed, writes beside the target directory.
func fuzzExtract(f *testing.F, kind string, seeds ...[]byte) {
	for _, seed := range seeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		parent := t.TempDir()
		file := filepath.Join(parent, "archive")
		dir := filepath.Join(parent, "out")
		if err := os.WriteFile(file, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		limits := Limits{MaxBytes: 1 << 20, MaxEntries: 1000, MaxPath: 4096}
		_ = Extract(context.Background(), Request{Package: "acme/pkg", Type: kind, File: file, Dir: dir, DistURL: "https://x/y.gz", Limits: limits})
		entries, err := os.ReadDir(parent)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 2 {
			t.Fatalf("extraction wrote beside the target: %v", entries)
		}
	})
}

func FuzzZip(f *testing.F) {
	seed, err := os.ReadFile(writeZip(f, []entry{{name: "pkg/a", body: "a"}, {name: "pkg/l", link: "x"}}))
	if err != nil {
		f.Fatal(err)
	}
	fuzzExtract(f, "zip", seed)
}

func FuzzTar(f *testing.F) {
	fuzzExtract(f, "tar", tarBytes(f, []entry{{name: "pkg/a", body: "a"}, {name: "pkg/l", link: "../x"}}))
}

func FuzzPhar(f *testing.F) {
	fuzzExtract(f, "phar", []byte("<?php __HALT_COMPILER(); ?>\r\n"))
}
