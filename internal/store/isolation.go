package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Mutation is something a script, plugin, patcher or person may do to an installed package file.
type Mutation struct {
	Name  string
	Apply func(path string) error
}

var Mutations = []Mutation{
	// PHP's file_put_contents and most editors saving in place: open with truncation, then write.
	{"write in place", func(path string) error { return os.WriteFile(path, []byte("<?php // changed\n"), 0o644) }},
	{"append", func(path string) error {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			return err
		}
		_, err = f.WriteString("// appended\n")
		return errors.Join(err, f.Close())
	}},
	// sed -i, Composer's atomic writes, and patch tools that write a new file and rename it over the old one.
	{"replace by rename", func(path string) error {
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, []byte("<?php // replaced\n"), 0o644); err != nil {
			return err
		}
		return os.Rename(tmp, path)
	}},
	{"chmod", func(path string) error {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if info.Mode().Perm()&0o200 != 0 {
			return os.Chmod(path, 0o444)
		}
		return os.Chmod(path, 0o644)
	}},
	{"change mtime", func(path string) error {
		old := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
		return os.Chtimes(path, old, old)
	}},
	{"delete", os.Remove},
	// A tool that finds a read-only file, makes it writable, then writes, as some installers and editors do.
	{"make writable, then write", func(path string) error {
		if err := os.Chmod(path, 0o644); err != nil {
			return err
		}
		return os.WriteFile(path, []byte("<?php // forced\n"), 0o644)
	}},
}

type Outcome string

const (
	Isolated    Outcome = "isolated"
	Leaks       Outcome = "LEAKS"
	Blocked     Outcome = "blocked"
	Unsupported Outcome = "unsupported"
)

// Result is one mutation of project A's copy of a package file, under one materialization setup.
type Result struct {
	Mode          Mode
	ReadOnlyStore bool
	Mutation      string
	Outcome       Outcome
	Detail        string
}

const packageFile = "vendor/acme/lib/src/Lib.php"

// CheckIsolation runs every mutation against a fresh store and two projects created under dir, which must be
// on the filesystem being tested.
func CheckIsolation(dir string) ([]Result, error) {
	var results []Result
	for _, readOnly := range []bool{false, true} {
		for _, mode := range Modes {
			for _, mutation := range Mutations {
				result, err := checkOne(dir, mode, readOnly, mutation)
				if err != nil {
					return nil, fmt.Errorf("%s, %s: %w", mode, mutation.Name, err)
				}
				results = append(results, result)
			}
		}
	}
	return results, nil
}

func checkOne(dir string, mode Mode, readOnly bool, mutation Mutation) (Result, error) {
	result := Result{Mode: mode, ReadOnlyStore: readOnly, Mutation: mutation.Name}
	root, err := os.MkdirTemp(dir, "isolation-*")
	if err != nil {
		return result, err
	}
	defer func() { _ = removeAll(root) }()

	store := filepath.Join(root, "store")
	if err := writeTree(store, readOnly); err != nil {
		return result, err
	}
	for _, project := range []string{"a", "b"} {
		if err := Materialize(store, filepath.Join(root, project), mode); err != nil {
			if errors.Is(err, ErrCloneUnsupported) {
				result.Outcome, result.Detail = Unsupported, err.Error()
				return result, nil
			}
			return result, err
		}
	}

	storeFile, fileA, fileB := filepath.Join(store, packageFile), filepath.Join(root, "a", packageFile), filepath.Join(root, "b", packageFile)
	storeBefore, bBefore := snapshot(storeFile), snapshot(fileB)
	if err := mutation.Apply(fileA); err != nil {
		result.Outcome, result.Detail = Blocked, err.Error()
		return result, nil
	}
	var changed []string
	if after := snapshot(storeFile); after != storeBefore {
		changed = append(changed, "store "+storeBefore.diff(after))
	}
	if after := snapshot(fileB); after != bBefore {
		changed = append(changed, "project B "+bBefore.diff(after))
	}
	if len(changed) > 0 {
		result.Outcome, result.Detail = Leaks, fmt.Sprint(changed)
		return result, nil
	}
	result.Outcome = Isolated
	return result, nil
}

// writeTree creates a small package in the store: a PHP file and an executable, optionally read-only.
func writeTree(store string, readOnly bool) error {
	files := map[string]fs.FileMode{packageFile: 0o644, "vendor/acme/lib/bin/tool": 0o755}
	for name, perm := range files {
		path := filepath.Join(store, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte("<?php // original "+name+"\n"), perm); err != nil {
			return err
		}
		if readOnly {
			if err := os.Chmod(path, perm&^0o222); err != nil {
				return err
			}
		}
	}
	return nil
}

type fileState struct {
	exists  bool
	content string
	perm    fs.FileMode
	mtime   time.Time
}

func snapshot(path string) fileState {
	info, err := os.Stat(path)
	if err != nil {
		return fileState{}
	}
	content, _ := os.ReadFile(path)
	return fileState{exists: true, content: string(content), perm: info.Mode().Perm(), mtime: info.ModTime()}
}

func (s fileState) diff(after fileState) string {
	switch {
	case s.exists != after.exists:
		return "existence changed"
	case s.content != after.content:
		return "content changed"
	case s.perm != after.perm:
		return fmt.Sprintf("mode changed %v to %v", s.perm, after.perm)
	default:
		return "mtime changed"
	}
}

// removeAll clears read-only bits first, since Windows refuses to delete read-only files.
func removeAll(root string) error {
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() {
			_ = os.Chmod(path, 0o644) // #nosec G122 -- clears read-only bits in an experiment directory before deleting it.
		}
		return nil
	})
	return os.RemoveAll(root)
}
