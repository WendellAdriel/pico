package archive

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type entry struct {
	name   string
	body   string
	mode   fs.FileMode
	link   string // symlink target
	hard   string // tar hardlink target
	dir    bool
	method uint16
}

func writeZip(t testing.TB, entries []entry) string {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, e := range entries {
		header := &zip.FileHeader{Name: e.name, Method: e.method}
		switch {
		case e.dir:
			header.SetMode(fs.ModeDir | 0o755)
		case e.link != "":
			header.SetMode(fs.ModeSymlink | 0o777)
			e.body = e.link
		default:
			mode := e.mode
			if mode == 0 {
				mode = 0o644
			}
			header.SetMode(mode)
		}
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
	return writeFile(t, "a.zip", buf.Bytes())
}

func tarBytes(t testing.TB, entries []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, e := range entries {
		header := &tar.Header{Name: e.name, Mode: int64(e.mode), Typeflag: tar.TypeReg, Size: int64(len(e.body))}
		if header.Mode == 0 {
			header.Mode = 0o644
		}
		switch {
		case e.dir:
			header.Typeflag, header.Size, header.Mode = tar.TypeDir, 0, 0o755
		case e.link != "":
			header.Typeflag, header.Linkname, header.Size, header.Mode = tar.TypeSymlink, e.link, 0, 0o777
		case e.hard != "":
			header.Typeflag, header.Linkname, header.Size = tar.TypeLink, e.hard, 0
		}
		if err := w.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if header.Size > 0 {
			if _, err := w.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func writeFile(t testing.TB, name string, content []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, content, 0o644); err != nil { // #nosec G703 -- a test fixture.
		t.Fatal(err)
	}
	return path
}

func extract(t *testing.T, kind, file string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	err := Extract(context.Background(), Request{Package: "acme/pkg", Type: kind, File: file, Dir: dir, Limits: DefaultLimits})
	return dir, err
}

func readTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	got := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == dir {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		rel = filepath.ToSlash(rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			got[rel] = "dir"
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			got[rel] = "link " + filepath.ToSlash(target)
		default:
			body, err := os.ReadFile(path) // #nosec G122 -- reads a test tree.
			if err != nil {
				return err
			}
			kind := "file"
			if info.Mode()&0o111 != 0 {
				kind = "exec"
			}
			got[rel] = kind + " " + string(body)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func assertTree(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	got := readTree(t, dir)
	if len(got) != len(want) {
		t.Fatalf("tree = %v, want %v", got, want)
	}
	for name, kind := range want {
		if got[name] != kind {
			t.Fatalf("%s = %q, want %q (tree %v)", name, got[name], kind, got)
		}
	}
}

func TestZipExtractsFilesModesAndContainedLinks(t *testing.T) {
	file := writeZip(t, []entry{
		{name: "pkg/", dir: true},
		{name: "pkg/a.txt", body: "a", method: zip.Deflate},
		{name: "pkg/empty"},
		{name: "pkg/bin/run", body: "#!/bin/sh", mode: 0o750},
		{name: "pkg/d/link", link: "../a.txt"},
		{name: `pkg\win\b.txt`, body: "b"},
	})
	dir, err := extract(t, "zip", file)
	if err != nil {
		t.Fatal(err)
	}
	assertTree(t, dir, map[string]string{
		"pkg": "dir", "pkg/a.txt": "file a", "pkg/empty": "file ", "pkg/bin": "dir", "pkg/bin/run": "exec #!/bin/sh",
		"pkg/d": "dir", "pkg/d/link": "link ../a.txt", "pkg/win": "dir", "pkg/win/b.txt": "file b",
	})
}

func TestUnsafeEntriesAreRejected(t *testing.T) {
	cases := map[string][]entry{
		"parent":            {{name: "../evil", body: "x"}},
		"nested parent":     {{name: "pkg/../../evil", body: "x"}},
		"backslash parent":  {{name: `pkg\..\..\evil`, body: "x"}},
		"absolute":          {{name: "/tmp/evil", body: "x"}},
		"drive":             {{name: "C:/evil", body: "x"}},
		"nul":               {{name: "pkg/a\x00b", body: "x"}},
		"escaping link":     {{name: "pkg/l", link: "../../etc/passwd"}},
		"absolute link":     {{name: "pkg/l", link: "/etc/passwd"}},
		"write through":     {{name: "pkg/l", link: "."}, {name: "pkg/l/x", body: "x"}},
		"link chain escape": {{name: "p", link: "."}, {name: "q", link: "p/../etc"}},
		"long path":         {{name: strings.Repeat("a/", 2049) + "x", body: "x"}},
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			dir := filepath.Join(parent, "out")
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			err := Extract(context.Background(), Request{Package: "acme/pkg", Type: "zip", File: writeZip(t, entries), Dir: dir, Limits: DefaultLimits})
			var unsafe *UnsafeEntryError
			if !errors.As(err, &unsafe) {
				t.Fatalf("err = %v, want an UnsafeEntryError", err)
			}
			if _, err := os.Lstat(filepath.Join(parent, "evil")); err == nil {
				t.Fatal("an entry was written outside the target directory")
			}
		})
	}
}

func TestLimits(t *testing.T) {
	file := writeZip(t, []entry{{name: "a", body: "12345"}, {name: "b", body: "12345"}})
	cases := map[string]Limits{
		"bytes":   {MaxBytes: 9, MaxEntries: 10, MaxPath: 100},
		"entries": {MaxBytes: 100, MaxEntries: 1, MaxPath: 100},
	}
	for name, limits := range cases {
		t.Run(name, func(t *testing.T) {
			err := Extract(context.Background(), Request{Package: "acme/pkg", Type: "zip", File: file, Dir: t.TempDir(), Limits: limits})
			if !errors.Is(err, ErrLimit) {
				t.Fatalf("err = %v, want ErrLimit", err)
			}
		})
	}
}

func TestZipBombMatchesComposer(t *testing.T) {
	file := writeZip(t, []entry{{name: "big", body: strings.Repeat("0", 51<<20), method: zip.Deflate}})
	_, err := extract(t, "zip", file)
	want := `Invalid zip file for "acme/pkg" with compression ratio >99% (possible zip bomb)`
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
}

func TestZipOpenErrorsMatchComposer(t *testing.T) {
	empty := writeFile(t, "empty.zip", nil)
	notZip := writeFile(t, "not.zip", []byte("plain text, not an archive"))
	for file, want := range map[string]string{
		empty:  "'" + empty + "' is a corrupted zip archive (0 bytes), try again.",
		notZip: "'" + notZip + "' is not a zip archive.",
	} {
		if _, err := extract(t, "zip", file); err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
	}
}

func TestValidateZipFindsTruncatedDownloads(t *testing.T) {
	file := writeZip(t, []entry{{name: "a", body: "a"}})
	if err := ValidateZip("acme/pkg", file); err != nil {
		t.Fatal(err)
	}
	content, _ := os.ReadFile(file)
	truncated := writeFile(t, "t.zip", content[:len(content)-22])
	want := "The downloaded archive for acme/pkg is truncated or corrupt, zip end of central directory not found (file size: " +
		strconv.Itoa(len(content)-22) + " bytes)"
	if err := ValidateZip("acme/pkg", truncated); err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
}

func TestTarFollowsPharData(t *testing.T) {
	entries := []entry{
		{name: "pkg/", dir: true},
		{name: "pkg/a.txt", body: "hi", mode: 0o600},
		{name: "pkg/bin/run", body: "x", mode: 0o750},
		{name: "pkg/d/link", link: "../a.txt"},
		{name: "pkg/esc", link: "../../../etc/passwd"},
		{name: "pkg/hard", hard: "pkg/a.txt"},
	}
	plain := tarBytes(t, entries)
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(plain)
	_ = zw.Close()
	// PharData writes every link as an empty file instead of following it.
	want := map[string]string{
		"pkg": "dir", "pkg/a.txt": "file hi", "pkg/bin": "dir", "pkg/bin/run": "exec x",
		"pkg/d": "dir", "pkg/d/link": "exec ", "pkg/esc": "exec ", "pkg/hard": "file ",
	}
	for name, content := range map[string][]byte{"plain": plain, "gzip": gz.Bytes()} {
		t.Run(name, func(t *testing.T) {
			dir, err := extract(t, "tar", writeFile(t, "a.tar", content))
			if err != nil {
				t.Fatal(err)
			}
			assertTree(t, dir, want)
		})
	}
}

func TestTarRejectsTraversal(t *testing.T) {
	_, err := extract(t, "tar", writeFile(t, "a.tar", tarBytes(t, []entry{{name: "../evil", body: "x"}})))
	var unsafe *UnsafeEntryError
	if !errors.As(err, &unsafe) {
		t.Fatalf("err = %v, want an UnsafeEntryError", err)
	}
}

func TestGzipWritesOneFileNamedAfterTheURL(t *testing.T) {
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write([]byte("<?php"))
	_ = zw.Close()
	dir := t.TempDir()
	err := Extract(context.Background(), Request{
		Package: "acme/pkg", Type: "gzip", File: writeFile(t, "x", gz.Bytes()), Dir: dir,
		DistURL: "https://example.org/dl/tool.php.gz?token=1", Limits: DefaultLimits,
	})
	if err != nil {
		t.Fatal(err)
	}
	assertTree(t, dir, map[string]string{"tool.php": "file <?php"})
}

func TestContentRootUnwrapsOneDirectory(t *testing.T) {
	dir := t.TempDir()
	for _, path := range []string{"pkg-1.0/src", "__MACOSX", "pkg-1.0/._x"} {
		if err := os.MkdirAll(filepath.Join(dir, path), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, ".DS_Store"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := ContentRoot(dir)
	if err != nil || root != filepath.Join(dir, "pkg-1.0") {
		t.Fatalf("root = %q, %v", root, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if root, _ := ContentRoot(dir); root != dir {
		t.Fatalf("root = %q, want %q", root, dir)
	}
}

// Platform::METADATA_NAME_REGEX is a PCRE pattern: its $ also matches before a final newline, and its
// case-insensitive group folds ASCII letters only, so ſ (U+017F) is not an s.
func TestContentRootReadsMetadataNamesAsPHPDoes(t *testing.T) {
	for name, metadata := range map[string]bool{"thumbs.db\n": true, "._x\n": true, "DESKTOP.INI": true, "thumbſ.db": false, "deſktop.ini": false, "._x\ny": false} {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "pkg-1.0"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		want := dir
		if metadata {
			want = filepath.Join(dir, "pkg-1.0")
		}
		if root, err := ContentRoot(dir); err != nil || root != want {
			t.Errorf("%q beside pkg-1.0: root %q, %v; want %q", name, root, err, want)
		}
	}
}

func TestUnknownTypeIsAnError(t *testing.T) {
	if _, err := extract(t, "7z", writeFile(t, "a", nil)); err == nil {
		t.Fatal("want an error")
	}
}

func TestXzUsesTarAndChecksItsOutput(t *testing.T) {
	if _, err := exec.LookPath("xz"); err != nil {
		t.Skip("xz is not installed")
	}
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "pkg", "a"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "a.tar.xz")
	if out, err := tarXz(t, file, src); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	dir, err := extract(t, "xz", file)
	if err != nil {
		t.Fatal(err)
	}
	assertTree(t, dir, map[string]string{"pkg": "dir", "pkg/a": "file a"})

	if err := os.Symlink("../../..", filepath.Join(src, "pkg", "up")); err != nil {
		t.Fatal(err)
	}
	if out, err := tarXz(t, file, src); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	_, err = extract(t, "xz", file)
	var unsafe *UnsafeEntryError
	if !errors.As(err, &unsafe) {
		t.Fatalf("err = %v, want an UnsafeEntryError", err)
	}
}

func TestMissingToolFailsLikeComposer(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	file := writeFile(t, "a.rar", []byte("Rar!"))
	_, err := extract(t, "rar", file)
	if err == nil || !strings.HasPrefix(err.Error(), "Failed to execute unrar x -- "+file) {
		t.Fatalf("err = %v", err)
	}
}

func tarXz(t *testing.T, file, src string) ([]byte, error) {
	return exec.CommandContext(t.Context(), "tar", "-cJf", file, "-C", src, "pkg").CombinedOutput() // #nosec G204 -- fixed tar command in tests.
}

func TestFileDistKeepsTheURLsFileName(t *testing.T) {
	dir := t.TempDir()
	err := Extract(context.Background(), Request{
		Package: "acme/pkg", Type: "file", File: writeFile(t, "x", []byte("#!/usr/bin/env php")), Dir: dir,
		DistURL: "https://example.org/dl/tool.phar?v=2", Limits: DefaultLimits,
	})
	if err != nil {
		t.Fatal(err)
	}
	assertTree(t, dir, map[string]string{"tool.phar": "file #!/usr/bin/env php"})
}

// An archive whose only entry is a symlink to a directory is refused rather than unwrapped (Composer
// a0cbd0659); a link to a file or to nothing stays package content.
func TestContentRootRefusesASymlinkedDirectory(t *testing.T) {
	for _, c := range []struct {
		target string
		refuse bool
	}{{".", true}, {t.TempDir(), true}, {"missing", false}} {
		dir := t.TempDir()
		if err := os.Symlink(c.target, filepath.Join(dir, "pkg")); err != nil {
			t.Fatal(err)
		}
		root, err := ContentRoot(dir)
		var refused *SymlinkRootError
		if errors.As(err, &refused) != c.refuse || (!c.refuse && root != dir) {
			t.Errorf("link to %q: root %q, err %v; want refused %v", c.target, root, err, c.refuse)
		}
	}
}
