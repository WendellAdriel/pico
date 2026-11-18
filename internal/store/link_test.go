package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// linkProject hardlinks the entry into a new project directory and returns that directory.
func linkProject(t *testing.T, s *Store, entry *Entry) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "pkg")
	if _, err := s.Materialize(entry, dir, Hardlink, 2); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestHardlinkSharesFilesAndCopiesExecutables(t *testing.T) {
	s := openStore(t)
	entry := importFiles(t, s, map[string]string{"src/a.php": "<?php", "bin/tool": "exec:#!/bin/sh"})
	dir := linkProject(t, s, entry)

	linked, err := os.Stat(filepath.Join(dir, "src", "a.php"))
	if err != nil {
		t.Fatal(err)
	}
	var sum string
	for _, f := range entry.Files {
		if f.Path == "src/a.php" {
			sum = f.SHA256
		}
	}
	stored, err := os.Stat(s.filePath(sum))
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(linked, stored) || linked.Mode().Perm() != 0o644 {
		t.Fatalf("src/a.php is not the store's 0644 file: same %v, mode %v", os.SameFile(linked, stored), linked.Mode())
	}
	tool, err := os.Stat(filepath.Join(dir, "bin", "tool"))
	if err != nil {
		t.Fatal(err)
	}
	if tool.Mode().Perm() != 0o755 {
		t.Fatalf("bin/tool mode %v, want 0755", tool.Mode())
	}
}

func TestStoreFilesCarryTheirSeal(t *testing.T) {
	s := openStore(t)
	entry := importFiles(t, s, map[string]string{"a": "one", "b": "two"})
	for _, f := range entry.Files {
		info, err := os.Stat(s.filePath(f.SHA256))
		if err != nil {
			t.Fatal(err)
		}
		if !info.ModTime().Equal(sealTime(f.SHA256)) {
			t.Errorf("%s has mtime %v, want %v", f.Path, info.ModTime(), sealTime(f.SHA256))
		}
	}
	if sealTime(entry.Files[0].SHA256).Equal(sealTime(entry.Files[1].SHA256)) {
		t.Error("two contents share a seal")
	}
	if check, err := s.CheckLinkable(entry, 2); err != nil || check != (LinkCheck{}) {
		t.Fatalf("CheckLinkable on a fresh entry = %+v, %v", check, err)
	}
}

// A chmod or touch through a link reaches the store, but the content holds: the store file gets its mode
// and seal back, and stays.
func TestCheckLinkableRepairsModeAndTime(t *testing.T) {
	s := openStore(t)
	entry := importFiles(t, s, map[string]string{"a.php": "<?php"})
	dir := linkProject(t, s, entry)
	file := filepath.Join(dir, "a.php")
	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	check, err := s.CheckLinkable(entry, 2)
	if err != nil || check != (LinkCheck{Repaired: 1}) {
		t.Fatalf("CheckLinkable = %+v, %v", check, err)
	}
	info, err := os.Stat(s.filePath(entry.Files[0].SHA256))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 || !info.ModTime().Equal(sealTime(entry.Files[0].SHA256)) {
		t.Fatalf("store file mode %v, mtime %v after repair", info.Mode(), info.ModTime())
	}
	if _, ok, _ := s.Entry(entry.ID()); !ok {
		t.Fatal("the repaired entry was removed")
	}
}

// A write through a link changes the store's content: the file and the entry leave the store, so the
// package is fetched again.
func TestCheckLinkableEvictsChangedContent(t *testing.T) {
	s := openStore(t)
	entry := importFiles(t, s, map[string]string{"a.php": "<?php", "b.php": "<?php // b"})
	dir := linkProject(t, s, entry)
	if err := os.WriteFile(filepath.Join(dir, "a.php"), []byte("<?php evil();"), 0o644); err != nil {
		t.Fatal(err)
	}
	check, err := s.CheckLinkable(entry, 2)
	if err != nil || !check.Evicted {
		t.Fatalf("CheckLinkable = %+v, %v", check, err)
	}
	var changed File
	for _, f := range entry.Files {
		if f.Path == "a.php" {
			changed = f
		}
	}
	if _, err := os.Lstat(s.filePath(changed.SHA256)); !os.IsNotExist(err) {
		t.Fatalf("the changed file is still in the store: %v", err)
	}
	if _, ok, _ := s.Entry(entry.ID()); ok {
		t.Fatal("the entry with a changed file is still in the store")
	}
	again := importFiles(t, s, map[string]string{"a.php": "<?php", "b.php": "<?php // b"})
	if check, err := s.CheckLinkable(again, 2); err != nil || check != (LinkCheck{}) {
		t.Fatalf("CheckLinkable after the import = %+v, %v", check, err)
	}
}

// A store file that predates sealing is hashed once and sealed, not evicted.
func TestCheckLinkableSealsOlderStoreFiles(t *testing.T) {
	s := openStore(t)
	entry := importFiles(t, s, map[string]string{"a": "old"})
	path := s.filePath(entry.Files[0].SHA256)
	if err := os.Chtimes(path, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if check, err := s.CheckLinkable(entry, 1); err != nil || check != (LinkCheck{Repaired: 1}) {
		t.Fatalf("CheckLinkable = %+v, %v", check, err)
	}
	if check, err := s.CheckLinkable(entry, 1); err != nil || check != (LinkCheck{}) {
		t.Fatalf("second CheckLinkable = %+v, %v", check, err)
	}
}
