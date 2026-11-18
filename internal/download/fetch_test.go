package download

import (
	"archive/zip"
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/WendellAdriel/pico/internal/store"
)

type zipEntry struct {
	name string
	body string
	mode fs.FileMode
}

func zipFile(t *testing.T, entries []zipEntry) string {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, e := range entries {
		header := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		header.SetMode(e.mode)
		f, err := w.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "archive.zip")
	if err := os.WriteFile(file, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return file
}

// unpackBy runs unpack on a copy of the archive, which unpack may remove.
func unpackBy(t *testing.T, s *store.Store, d *Downloader, file, distType string) *store.Entry {
	t.Helper()
	staging, err := s.TempDir()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(staging) })
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(staging, "archive."+distType)
	if err := os.WriteFile(copied, data, 0o644); err != nil { // #nosec G703 -- a path the test built.
		t.Fatal(err)
	}
	entry, _, err := d.unpack(context.Background(), s, Dist{Name: "a/b", Type: distType, URL: "https://example.org/a.zip"}, copied, "")
	if err != nil {
		t.Fatal(err)
	}
	return entry
}

// A zip streamed into the store gives the index that extracting it and importing the tree gives. The
// "file" dist type takes the extract path for the same bytes.
func TestStreamedZipMatchesExtraction(t *testing.T) {
	cases := map[string][]zipEntry{
		"one top directory": {
			{"pkg/", "", fs.ModeDir | 0o755},
			{"pkg/src/A.php", "<?php class A {}", 0o644},
			{"pkg/bin/tool", "#!/bin/sh", 0o755},
			{"pkg/empty/", "", fs.ModeDir | 0o755},
			{"pkg/src/b.txt", "b", 0o644},
			{"pkg/src.txt", "c", 0o644},
			{"__MACOSX/._A.php", "meta", 0o644},
		},
		"files at the top": {
			{"a.php", "<?php", 0o644},
			{"src/b.php", "<?php // b", 0o644},
			{"src/deep/", "", fs.ModeDir | 0o755},
		},
		"one top file": {
			{"README", "read me", 0o644},
		},
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			file := zipFile(t, entries)
			streamedStore, extractedStore := storeFor(t), storeFor(t)
			parsed := &inspector{}
			streamed := unpackBy(t, streamedStore, &Downloader{Inspect: parsed}, file, "zip")
			extracted := extractThenImport(t, extractedStore, file)
			if !reflect.DeepEqual(streamed, extracted) {
				t.Fatalf("streamed %+v\nextracted %+v", streamed, extracted)
			}
			for _, f := range streamed.Files {
				if filepath.Ext(f.Path) == ".php" && parsed.seen[f.SHA256] == "" {
					t.Errorf("%s was not inspected", f.Path)
				}
			}
		})
	}
}

// A zip with a symlink needs the extraction path, which keeps the link.
func TestZipWithASymlinkIsExtracted(t *testing.T) {
	file := zipFile(t, []zipEntry{{"pkg/a.php", "<?php", 0o644}, {"pkg/link.php", "a.php", fs.ModeSymlink | 0o777}})
	entry := unpackBy(t, storeFor(t), &Downloader{}, file, "zip")
	var link string
	for _, f := range entry.Files {
		if f.Path == "link.php" {
			link = f.Link
		}
	}
	if link != "a.php" {
		t.Fatalf("link.php points at %q in %+v", link, entry.Files)
	}
}

func storeFor(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// extractThenImport unpacks the zip by hand, picks the content root as Composer does and imports the
// tree: a reference that shares no code with the streamed path.
func extractThenImport(t *testing.T, s *store.Store, file string) *store.Entry {
	t.Helper()
	staging, err := s.TempDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(staging, "files")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	reader, err := zip.OpenReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	for _, f := range reader.File {
		target := filepath.Join(dir, filepath.FromSlash(f.Name))
		if f.Mode().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		var body bytes.Buffer
		_, err = body.ReadFrom(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, body.Bytes(), f.Mode().Perm()); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(target, f.Mode().Perm()); err != nil {
			t.Fatal(err)
		}
	}
	root := dir
	if entries, _ := os.ReadDir(dir); len(entries) > 0 {
		var content []os.DirEntry
		for _, e := range entries {
			if e.Name() != "__MACOSX" {
				content = append(content, e)
			}
		}
		if len(content) == 1 && content[0].IsDir() {
			root = filepath.Join(dir, content[0].Name())
		}
	}
	entry, err := s.Import(root, "")
	if err != nil {
		t.Fatal(err)
	}
	return entry
}

type inspector struct {
	mu   sync.Mutex
	seen map[string]string
}

func (r *inspector) Wants(rel string) bool { return filepath.Ext(rel) == ".php" }

func (r *inspector) Inspect(sum string, content []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.seen == nil {
		r.seen = map[string]string{}
	}
	r.seen[sum] = string(content)
}
