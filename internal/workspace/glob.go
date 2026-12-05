package workspace

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// checkGlob rejects a member glob that could leave the root: an absolute path or a ".." segment.
func checkGlob(glob string) bool {
	if strings.HasPrefix(glob, "/") || strings.HasPrefix(glob, "~") {
		return false
	}
	return !slices.Contains(strings.Split(glob, "/"), "..")
}

// globSegments splits a glob into path segments, without empty and "." segments.
func globSegments(glob string) []string {
	var segments []string
	for _, segment := range strings.Split(glob, "/") {
		if segment != "" && segment != "." {
			segments = append(segments, segment)
		}
	}
	return segments
}

// skipped reports the folders discovery never enters: vendor/ and dot folders.
func skipped(name string) bool {
	return name == "vendor" || strings.HasPrefix(name, ".")
}

// globDirs returns the folders under root that the glob matches, as slash paths relative to root ("."
// for root itself). "*" matches within one segment and "**" any number of segments.
func globDirs(root, glob string) []string {
	found := map[string]bool{}
	var walk func(rel string, segments []string)
	walk = func(rel string, segments []string) {
		if len(segments) == 0 {
			found[rel] = true
			return
		}
		segment, rest := segments[0], segments[1:]
		if segment == "**" {
			walk(rel, rest)
			for _, child := range subdirs(root, rel) {
				walk(join(rel, child), segments)
			}
			return
		}
		for _, child := range subdirs(root, rel) {
			if matched, _ := path.Match(segment, child); matched {
				walk(join(rel, child), rest)
			}
		}
	}
	walk(".", globSegments(glob))
	dirs := make([]string, 0, len(found))
	for dir := range found {
		dirs = append(dirs, dir)
	}
	slices.Sort(dirs)
	return dirs
}

// matchPath reports whether a slash path relative to the root matches the glob, with globDirs' rules.
func matchPath(glob, rel string) bool {
	var parts []string
	if rel != "." {
		parts = strings.Split(rel, "/")
	}
	return matchSegments(globSegments(glob), parts)
}

func matchSegments(segments, parts []string) bool {
	if len(segments) == 0 {
		return len(parts) == 0
	}
	if segments[0] == "**" {
		for i := 0; i <= len(parts); i++ {
			if matchSegments(segments[1:], parts[i:]) {
				return true
			}
		}
		return false
	}
	if len(parts) == 0 {
		return false
	}
	matched, _ := path.Match(segments[0], parts[0])
	return matched && matchSegments(segments[1:], parts[1:])
}

// subdirs lists the folders discovery may enter inside root/rel, sorted by name.
func subdirs(root, rel string) []string {
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return nil
	}
	var names []string
	for _, entry := range entries {
		if skipped(entry.Name()) {
			continue
		}
		// Symlinked folders are not followed, so "**" cannot loop.
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	return names
}

func join(rel, name string) string {
	if rel == "." {
		return name
	}
	return rel + "/" + name
}
