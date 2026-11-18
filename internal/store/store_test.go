package store

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func openStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// stage writes files into a new temporary directory of the store, as an extraction would.
func stage(t *testing.T, s *Store, files map[string]string) string {
	t.Helper()
	dir, err := s.TempDir()
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		switch {
		case strings.HasPrefix(content, "link:"):
			if err := os.Symlink(strings.TrimPrefix(content, "link:"), path); err != nil {
				t.Fatal(err)
			}
		case content == "dir":
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
		case strings.HasPrefix(content, "exec:"):
			if err := os.WriteFile(path, []byte(strings.TrimPrefix(content, "exec:")), 0o755); err != nil {
				t.Fatal(err)
			}
		default:
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

func importFiles(t *testing.T, s *Store, files map[string]string) *Entry {
	t.Helper()
	entry, err := s.Import(stage(t, s, files), "")
	if err != nil {
		t.Fatal(err)
	}
	return entry
}

func storedFiles(t *testing.T, s *Store) int {
	t.Helper()
	count := 0
	err := filepath.WalkDir(filepath.Join(s.Root(), "files"), func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			count++
		}
		return err
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return count
}

func TestImportSharesFilesAcrossPackages(t *testing.T) {
	s := openStore(t)
	one := importFiles(t, s, map[string]string{"src/A.php": "<?php // shared", "README": "one"})
	two := importFiles(t, s, map[string]string{"lib/A.php": "<?php // shared", "README": "two"})
	if one.Integrity == two.Integrity {
		t.Fatal("different trees got the same integrity")
	}
	if got := storedFiles(t, s); got != 3 {
		t.Fatalf("stored %d files, want 3 (the shared one once)", got)
	}
	again := importFiles(t, s, map[string]string{"src/A.php": "<?php // shared", "README": "one"})
	if again.Integrity != one.Integrity || storedFiles(t, s) != 3 {
		t.Fatal("importing the same tree again changed the store")
	}
}

func TestImportIntegrityIsTheTreeHash(t *testing.T) {
	s := openStore(t)
	files := map[string]string{"a": "a", "bin/run": "exec:#!", "empty": "", "l": "link:a", "keep/": "dir"}
	if runtime.GOOS == "windows" {
		delete(files, "l")
	}
	dir := stage(t, s, files)
	want, err := TreeHash(dir)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := s.Import(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if entry.Integrity != want {
		t.Fatalf("integrity = %s, want %s", entry.Integrity, want)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the staging directory was left behind")
	}
}

func TestImportRejectsAnUnexpectedIntegrity(t *testing.T) {
	s := openStore(t)
	dir := stage(t, s, map[string]string{"a": "a"})
	_, err := s.Import(dir, "sha256-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	var mismatch *IntegrityError
	if !errors.As(err, &mismatch) {
		t.Fatalf("err = %v, want an IntegrityError", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(s.Root(), "packages")); len(entries) != 0 {
		t.Fatal("a package with the wrong integrity was published")
	}
}

func TestMaterializeRecreatesTheTree(t *testing.T) {
	s := openStore(t)
	files := map[string]string{"a.php": "a", "bin/run": "exec:#!", "empty": "", "keep/": "dir", "l": "link:a.php", "src/deep/nested/x.php": "x"}
	if runtime.GOOS == "windows" {
		delete(files, "l")
	}
	entry := importFiles(t, s, files)
	dst := filepath.Join(t.TempDir(), "pkg")
	report, err := s.Materialize(entry, dst, Copy, 4)
	if err != nil {
		t.Fatal(err)
	}
	if report.Files != 4 || report.Fallbacks != 0 {
		t.Fatalf("report = %+v", report)
	}
	got, err := TreeHash(dst)
	if err != nil {
		t.Fatal(err)
	}
	if got != entry.Integrity {
		t.Fatal("the materialized tree differs from the store entry")
	}
	if info, err := os.Stat(filepath.Join(dst, "keep")); err != nil || !info.IsDir() {
		t.Fatal("the empty directory is missing")
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(filepath.Join(dst, "bin/run")); info.Mode()&0o111 == 0 {
			t.Fatal("bin/run lost its executable bit")
		}
		if info, _ := os.Stat(filepath.Join(dst, "a.php")); info.Mode()&0o111 != 0 {
			t.Fatal("a.php became executable")
		}
	}
}

func TestMaterializedFilesArePrivate(t *testing.T) {
	s := openStore(t)
	entry := importFiles(t, s, map[string]string{"a.php": "original"})
	a := filepath.Join(t.TempDir(), "a")
	b := filepath.Join(t.TempDir(), "b")
	for _, dst := range []string{a, b} {
		if _, err := s.Materialize(entry, dst, CloneOrCopy(), 1); err != nil {
			t.Fatal(err)
		}
	}
	// Writes in place and a chmod, the two changes that leak through hardlinks (decision 0005).
	if err := os.WriteFile(filepath.Join(a, "a.php"), []byte("patched"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(a, "a.php"), 0o600); err != nil {
		t.Fatal(err)
	}
	if body, _ := os.ReadFile(filepath.Join(b, "a.php")); string(body) != "original" {
		t.Fatal("project B saw project A's edit")
	}
	problems, err := s.Verify()
	if err != nil || len(problems) != 0 {
		t.Fatalf("store changed: %v, %v", problems, err)
	}
}

func TestMaterializeRefusesAnEscapingIndex(t *testing.T) {
	s := openStore(t)
	entry := importFiles(t, s, map[string]string{"a": "a"})
	entry.Files[0].Path = "../escaped"
	dst := filepath.Join(t.TempDir(), "pkg")
	if _, err := s.Materialize(entry, dst, Copy, 1); err == nil {
		t.Fatal("want an error")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dst), "escaped")); err == nil {
		t.Fatal("a file was written outside the target")
	}
}

func TestKeysRecordProvenance(t *testing.T) {
	s := openStore(t)
	entry := importFiles(t, s, map[string]string{"a": "a"})
	key := "zip https://example.org/a.zip abc123"
	if _, ok, _ := s.Resolve(key); ok {
		t.Fatal("unknown key resolved")
	}
	if err := s.Remember(key, entry.Integrity, Computed); err != nil {
		t.Fatal(err)
	}
	if err := s.Remember(key, entry.Integrity, ShasumVerified); err != nil {
		t.Fatal(err)
	}
	// A weaker source never downgrades what was verified before.
	if err := s.Remember(key, entry.Integrity, Computed); err != nil {
		t.Fatal(err)
	}
	record, ok, err := s.Resolve(key)
	if err != nil || !ok || record.Index != entry.ID() || record.Provenance != ShasumVerified {
		t.Fatalf("record = %+v, %v, %v", record, ok, err)
	}

	// A record from before index IDs has no "index" field; it reads as unknown, so the package is fetched again.
	old := `{"key": "` + key + `", "integrity": "` + entry.Integrity + `", "provenance": "computed"}`
	if err := os.WriteFile(s.keyPath(key), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.Resolve(key); ok || err != nil {
		t.Fatalf("an old record resolved (%v, %v)", ok, err)
	}
}

// Index and key files are published without fsync, so a crash can leave one empty or cut short.
func TestDamagedIndexesAndKeysReadAsMissing(t *testing.T) {
	for name, content := range map[string]string{"empty": "", "cut short": `{"files": [{"path": "a`} {
		t.Run(name, func(t *testing.T) {
			s := openStore(t)
			files := map[string]string{"a": "a"}
			entry := importFiles(t, s, files)
			key := "zip https://example.org/a.zip abc123"
			if err := s.Remember(key, entry.Integrity, ShasumVerified); err != nil {
				t.Fatal(err)
			}
			index, err := s.packagePath(entry.ID())
			if err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{index, s.keyPath(key)} {
				if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if _, ok, err := s.Entry(entry.ID()); ok || err != nil {
				t.Fatalf("a damaged index loaded (%v, %v)", ok, err)
			}
			if _, ok, err := s.Resolve(key); ok || err != nil {
				t.Fatalf("a damaged key resolved (%v, %v)", ok, err)
			}

			// Fetching the package again replaces both files.
			importFiles(t, s, files)
			if err := s.Remember(key, entry.Integrity, ShasumVerified); err != nil {
				t.Fatal(err)
			}
			if _, ok, err := s.Entry(entry.ID()); !ok || err != nil {
				t.Fatalf("the index was not rewritten (%v, %v)", ok, err)
			}
			if _, ok, err := s.Resolve(key); !ok || err != nil {
				t.Fatalf("the key was not rewritten (%v, %v)", ok, err)
			}

			// Prune removes damaged files instead of failing on them. Leases are written without a sync too.
			lease, err := s.LeasePath(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{index, s.keyPath(key), lease} {
				if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.Prune(context.Background(), time.Now(), 0); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{index, s.keyPath(key), lease} {
				if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("prune kept the damaged %s (%v)", path, err)
				}
			}
		})
	}
}

func TestPruneKeepsLeasedAndRecentEntries(t *testing.T) {
	s := openStore(t)
	leased := importFiles(t, s, map[string]string{"a": "leased", "shared": "shared"})
	recent := importFiles(t, s, map[string]string{"b": "recent"})
	old := importFiles(t, s, map[string]string{"c": "old", "shared": "shared"})
	gone := importFiles(t, s, map[string]string{"d": "gone"})
	project := t.TempDir()
	removed := filepath.Join(t.TempDir(), "removed")
	if err := s.Lease(project, []string{leased.Integrity}); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(removed, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s.Lease(removed, []string{gone.Integrity}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(removed); err != nil {
		t.Fatal(err)
	}
	if err := s.Remember("old key", old.Integrity, Computed); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(8 * 24 * time.Hour)
	if err := s.Touch(recent.Integrity, now); err != nil {
		t.Fatal(err)
	}
	report, err := s.Prune(context.Background(), now, 7*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if report.Packages != 2 || report.Files != 2 {
		t.Fatalf("report = %+v, want 2 packages and 2 files", report)
	}
	for _, e := range []*Entry{leased, recent} {
		if _, ok, err := s.Entry(e.Integrity); !ok || err != nil {
			t.Fatalf("%s was pruned", e.Integrity)
		}
	}
	for _, e := range []*Entry{old, gone} {
		if _, ok, _ := s.Entry(e.Integrity); ok {
			t.Fatalf("%s was kept", e.Integrity)
		}
	}
	if _, ok, _ := s.Resolve("old key"); ok {
		t.Fatal("a key to a pruned entry survived")
	}
	if storedFiles(t, s) != 3 {
		t.Fatal("prune removed a file a kept entry still uses")
	}
}

func TestVerifyAndRepair(t *testing.T) {
	s := openStore(t)
	good := importFiles(t, s, map[string]string{"a": "good"})
	bad := importFiles(t, s, map[string]string{"b": "bad"})
	path := s.filePath(bad.Files[0].SHA256)
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	problems, err := s.Verify()
	if err != nil || len(problems) != 1 || problems[0].ID != bad.ID() {
		t.Fatalf("problems = %v, %v", problems, err)
	}
	if _, err := s.Repair(context.Background(), problems); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Entry(bad.Integrity); ok {
		t.Fatal("the corrupted entry survived repair")
	}
	if _, ok, _ := s.Entry(good.Integrity); !ok {
		t.Fatal("repair removed a good entry")
	}
	if problems, _ := s.Verify(); len(problems) != 0 {
		t.Fatalf("problems after repair: %v", problems)
	}
}

func TestExportImportRoundTrip(t *testing.T) {
	from := openStore(t)
	entry := importFiles(t, from, map[string]string{"a": "a", "b/c": "c"})
	if err := from.Remember("key", entry.Integrity, ShasumVerified); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err := from.Export(&archive, []string{entry.Integrity}); err != nil {
		t.Fatal(err)
	}
	to := openStore(t)
	if err := to.ImportExport(bytes.NewReader(archive.Bytes())); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := to.Entry(entry.Integrity); !ok {
		t.Fatal("the entry did not arrive")
	}
	// Nothing on this machine checked the shasum, so the imported key is only computed.
	if record, ok, _ := to.Resolve("key"); !ok || record.Provenance != Computed {
		t.Fatalf("record = %+v", record)
	}
	var tampered bytes.Buffer
	tw := tar.NewWriter(&tampered)
	sum := sha256.Sum256([]byte("c"))
	if err := writeTarFile(tw, exportFormat, []byte(FormatVersion)); err != nil {
		t.Fatal(err)
	}
	if err := writeTarFile(tw, "files/"+hex.EncodeToString(sum[:]), []byte("x")); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	if err := openStore(t).ImportExport(&tampered); err == nil || !strings.Contains(err.Error(), "does not match its hash") {
		t.Fatalf("err = %v, want a hash mismatch", err)
	}
}

func TestConcurrentImportsOfOneTree(t *testing.T) {
	s := openStore(t)
	var wg sync.WaitGroup
	results := make([]string, 16)
	errs := make([]error, 16)
	for i := range results {
		dir := stage(t, s, map[string]string{"a": "same", "b/c": "same tree"})
		wg.Go(func() {
			entry, err := s.Import(dir, "")
			errs[i] = err
			if err == nil {
				results[i] = entry.Integrity
			}
		})
	}
	wg.Wait()
	for i := range results {
		if errs[i] != nil || results[i] != results[0] {
			t.Fatalf("import %d: %s, %v", i, results[i], errs[i])
		}
	}
	if storedFiles(t, s) != 2 {
		t.Fatalf("stored %d files", storedFiles(t, s))
	}
	if problems, err := s.Verify(); err != nil || len(problems) != 0 {
		t.Fatalf("%v %v", problems, err)
	}
}

func TestDefaultDir(t *testing.T) {
	env := map[string]string{"PICO_STORE_DIR": "/custom/store", "HOME": "/home/u", "LOCALAPPDATA": `C:\\Users\\u\\AppData\\Local`}
	getenv := func(key string) (string, bool) { v, ok := env[key]; return v, ok }
	if dir, err := DefaultDir(getenv); err != nil || dir != "/custom/store" {
		t.Fatalf("dir = %q, %v", dir, err)
	}
	delete(env, "PICO_STORE_DIR")
	dir, err := DefaultDir(getenv)
	if err != nil || filepath.Base(dir) != "store" || filepath.Base(filepath.Dir(dir)) != "pico" {
		t.Fatalf("dir = %q, %v", dir, err)
	}
	if runtime.GOOS == "linux" {
		env["XDG_DATA_HOME"] = "/data"
		if dir, _ := DefaultDir(getenv); dir != "/data/pico/store" {
			t.Fatalf("dir = %q", dir)
		}
	}
}

func TestLocalChangesMatchesComparer(t *testing.T) {
	s := openStore(t)
	entry := importFiles(t, s, map[string]string{
		"a.php": "a", "src/b.php": "b", "src/c.php": "c", "empty.txt": "", "link": "link:a.php", "gone/d.php": "d",
	})
	dir := filepath.Join(t.TempDir(), "lib")
	if _, err := s.Materialize(entry, dir, CloneOrCopy(), 2); err != nil {
		t.Fatal(err)
	}
	if changes, err := entry.LocalChanges(dir); err != nil || changes != "" {
		t.Fatalf("fresh install: %q, %v", changes, err)
	}
	edits := map[string]string{"src/b.php": "B", "new.php": "n", "src/new.php": "n", "added-empty.txt": ""}
	for name, content := range edits {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"src/c.php", "gone/d.php", "empty.txt", "link"} {
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(name))); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("src/b.php", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	want := "./link\r\n\r\n./src/b.php\r\n\r\n./gone/d.php\r\n\r\n./src/c.php\r\n\r\n./new.php\r\n\r\n./src/new.php"
	if changes, err := entry.LocalChanges(dir); err != nil || changes != want {
		t.Fatalf("changes = %q, %v", changes, err)
	}
}

func TestImportRejectsALinkLeavingThePackage(t *testing.T) {
	s := openStore(t)
	dir := stage(t, s, map[string]string{"file": "a", "l": "link:../x"})
	if _, err := s.Import(dir, ""); err == nil || !strings.Contains(err.Error(), "leaves the package") {
		t.Fatalf("err = %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(s.Root(), "packages")); len(entries) != 0 || storedFiles(t, s) != 0 {
		t.Fatal("the rejected package was published")
	}
}

func TestImportKeepsExecuteBitsPerIndex(t *testing.T) {
	s := openStore(t)
	plain := importFiles(t, s, map[string]string{"bin": "x"})
	executable := importFiles(t, s, map[string]string{"bin": "exec:x"})
	if plain.Integrity != executable.Integrity || plain.ID() == executable.ID() {
		t.Fatalf("ids %s and %s, integrities %s and %s", plain.ID(), executable.ID(), plain.Integrity, executable.Integrity)
	}
	if plain.ID() != plain.Integrity || IntegrityOf(executable.ID()) != executable.Integrity {
		t.Fatalf("plain id %s, executable id %s", plain.ID(), executable.ID())
	}
	for _, want := range []*Entry{plain, executable} {
		stored, ok, err := s.Entry(want.ID())
		if err != nil || !ok || stored.Files[0].Exec != want.Files[0].Exec {
			t.Fatalf("Entry(%s) = %+v, %v, %v", want.ID(), stored, ok, err)
		}
	}
	if storedFiles(t, s) != 1 {
		t.Fatal("the shared content was stored twice")
	}
}

// A package's composer.json is readable from its entry, without materializing the package.
func TestReadFileReturnsAnEntryFile(t *testing.T) {
	s := openStore(t)
	entry := importFiles(t, s, map[string]string{"composer.json": `{"name": "acme/x"}`, "src/A.php": "<?php"})
	data, err := s.ReadFile(entry, "composer.json")
	if err != nil || string(data) != `{"name": "acme/x"}` {
		t.Fatalf("got %q, %v", data, err)
	}
	if _, err := s.ReadFile(entry, "missing.json"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing file: %v", err)
	}
}
