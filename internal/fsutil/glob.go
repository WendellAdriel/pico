package fsutil

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// GlobDirs is PHP's glob with GLOB_BRACE | GLOB_ONLYDIR: the directories matching a pattern, without a
// trailing separator. As in the C library, "*", "?" and "[...]" never match a leading dot, a backslash
// escapes the next character, and each brace alternative's matches are sorted on their own. Unbalanced
// braces are not supported.
func GlobDirs(pattern string) []string {
	var dirs []string
	for _, alternative := range expandBraces(pattern) {
		matches := globPattern(alternative)
		// The C library sorts the marked names, so "a-b/" comes before "a/".
		slices.SortFunc(matches, func(a, b string) int { return strings.Compare(a+"/", b+"/") })
		dirs = append(dirs, matches...)
	}
	return dirs
}

// expandBraces expands the first unescaped {a,b} group, then the groups in each result, as glibc does.
func expandBraces(pattern string) []string {
	open := -1
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			i++
		case '{':
			open = i
		}
		if open >= 0 {
			break
		}
	}
	if open < 0 {
		return []string{pattern}
	}
	depth, start := 0, open+1
	var alternatives []string
	for i := open; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			i++
		case '{':
			depth++
		case ',':
			if depth == 1 {
				alternatives = append(alternatives, pattern[start:i])
				start = i + 1
			}
		case '}':
			depth--
			if depth == 0 {
				alternatives = append(alternatives, pattern[start:i])
				var out []string
				for _, alt := range alternatives {
					out = append(out, expandBraces(pattern[:open]+alt+pattern[i+1:])...)
				}
				return out
			}
		}
	}
	return []string{pattern}
}

func hasMagic(segment string) bool {
	for i := 0; i < len(segment); i++ {
		switch segment[i] {
		case '\\':
			i++
		case '*', '?', '[':
			return true
		}
	}
	return false
}

func unescape(segment string) string {
	var b strings.Builder
	for i := 0; i < len(segment); i++ {
		if segment[i] == '\\' && i+1 < len(segment) {
			i++
		}
		b.WriteByte(segment[i])
	}
	return b.String()
}

// globPattern matches one brace-free pattern, segment by segment.
func globPattern(pattern string) []string {
	pattern = filepath.ToSlash(pattern)
	root := ""
	if volume := filepath.VolumeName(pattern); volume != "" {
		root, pattern = volume, pattern[len(volume):]
	}
	if strings.HasPrefix(pattern, "/") {
		root += "/"
		pattern = strings.TrimLeft(pattern, "/")
	}
	candidates := []string{root}
	segments := strings.Split(strings.TrimRight(pattern, "/"), "/")
	for _, segment := range segments {
		if segment == "" {
			continue
		}
		var next []string
		for _, base := range candidates {
			if !hasMagic(segment) {
				next = append(next, base+unescape(segment)+"/")
				continue
			}
			dir := base
			if dir == "" {
				dir = "."
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			matcher := strings.ReplaceAll(segment, "[!", "[^")
			names := []string{".", ".."}
			for _, entry := range entries {
				names = append(names, entry.Name())
			}
			for _, name := range names {
				if strings.HasPrefix(name, ".") && !strings.HasPrefix(segment, ".") {
					continue
				}
				if ok, _ := path.Match(matcher, name); ok {
					next = append(next, base+name+"/")
				}
			}
		}
		candidates = next
	}
	var dirs []string
	for _, candidate := range candidates {
		dir := strings.TrimRight(candidate, "/")
		if dir == "" {
			dir = "/"
		}
		if info, err := os.Stat(filepath.FromSlash(dir)); err == nil && info.IsDir() {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}
