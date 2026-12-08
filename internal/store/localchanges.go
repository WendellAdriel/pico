package store

import (
	"crypto/sha256"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
)

// LocalChanges is FileDownloader::getLocalChanges for a dist install: the files under dir that differ
// from the entry, in Comparer's format. Like Comparer, it ignores empty files, directories and modes.
func (e *Entry) LocalChanges(dir string) (string, error) {
	installed, err := comparableTree(dir)
	if err != nil {
		return "", err
	}
	expected := map[string]File{}
	var changed, removed, added []string
	for _, f := range e.Files {
		if f.Link == "" && f.Size == 0 {
			continue
		}
		expected[f.Path] = f
		have, ok := installed[f.Path]
		switch {
		case !ok:
			removed = append(removed, f.Path)
		case f.Link != have.Link || f.Size != have.Size:
			changed = append(changed, f.Path)
		case f.Link == "":
			sum, err := fsutil.HashFile(filepath.Join(dir, filepath.FromSlash(f.Path)), sha256.New())
			if err != nil {
				return "", err
			}
			if sum != f.SHA256 {
				changed = append(changed, f.Path)
			}
		}
	}
	for name := range installed {
		if _, ok := expected[name]; !ok {
			added = append(added, name)
		}
	}
	var items []string
	for _, section := range [][]string{changed, removed, added} {
		slices.Sort(section)
		for _, name := range section {
			items = append(items, "./"+name)
		}
	}
	return strings.Join(items, "\r\n\r\n"), nil
}

// comparableTree lists the links and nonempty files under dir without following links.
func comparableTree(dir string) (map[string]File, error) {
	files := map[string]File{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.Type()&fs.ModeSymlink != 0 {
			target, err := os.Readlink(p)
			files[rel] = File{Path: rel, Link: filepath.ToSlash(target)}
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err == nil && info.Size() > 0 {
			files[rel] = File{Path: rel, Size: info.Size()}
		}
		return err
	})
	return files, err
}
