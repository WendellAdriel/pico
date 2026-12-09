package archive

import (
	"io"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
)

// Sink takes a package tree as an archive is read. Paths are relative to the content root, and File is
// called from several goroutines.
type Sink interface {
	File(rel string, exec bool, r io.Reader) error
	Dir(rel string)
}

// StreamZip hands the content root (ContentRoot) of a zip dist to sink, so the tree never lands on disk
// first. It returns false with no error, having passed nothing, for an archive only Extract handles.
func StreamZip(r Request, sink Sink) (bool, error) {
	if r.Type != "zip" {
		return false, nil
	}
	reader, err := openZip(r)
	if err != nil {
		return true, err
	}
	defer func() { _ = reader.Close() }()
	plan, dirs, ok := newTree("", r.Limits).planZip(reader.File)
	if !ok || slices.ContainsFunc(dirs, hasNewline) || slices.ContainsFunc(plan, func(f zipFile) bool { return hasNewline(f.rel) }) {
		return false, nil
	}
	root := zipRoot(plan, dirs)
	for _, d := range dirs {
		if rel, ok := underRoot(root, d); ok {
			sink.Dir(rel)
		}
	}
	plan = slices.DeleteFunc(plan, func(f zipFile) bool {
		_, ok := underRoot(root, f.rel)
		return !ok
	})
	err = inParallel(len(plan), func(i int) error {
		f := plan[i]
		rc, err := f.entry.Open()
		if err != nil {
			return err
		}
		defer func() { _ = rc.Close() }()
		rel, _ := underRoot(root, f.rel)
		return sink.File(rel, f.perm&0o111 != 0, rc)
	})
	if err != nil {
		return true, corruptZip(r.Package, err)
	}
	return true, nil
}

// The store cannot hold such names; Extract and Import report them.
func hasNewline(rel string) bool { return strings.Contains(rel, "\n") }

// zipRoot is ContentRoot for a planned archive: its only top-level directory besides OS metadata, or ""
// for the archive's own root.
func zipRoot(plan []zipFile, dirs []string) string {
	top := map[string]bool{}
	for _, f := range plan {
		top[firstPart(f.rel)] = true
	}
	for _, d := range dirs {
		top[firstPart(d)] = true
	}
	var content []string
	for name := range top {
		if !fsutil.IsMetadataName(name) {
			content = append(content, name)
		}
	}
	if len(content) != 1 || !slices.Contains(dirs, content[0]) {
		return ""
	}
	return content[0]
}

func firstPart(rel string) string {
	first, _, _ := strings.Cut(rel, "/")
	return first
}

// underRoot returns rel relative to root, and false for the root itself or a path outside it.
func underRoot(root, rel string) (string, bool) {
	if root == "" {
		return rel, true
	}
	return strings.CutPrefix(rel, root+"/")
}
