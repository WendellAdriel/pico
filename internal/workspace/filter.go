package workspace

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

// Filter is one --filter value: members by name or path, optionally with the members they depend on
// ("x...") or the members that depend on them ("...x"). A leading "!" removes what it selects.
type Filter struct {
	Text         string
	Exclude      bool
	Dependencies bool
	Dependents   bool
	// pattern is a name glob, or with byPath a folder glob relative to the working directory.
	pattern string
	byPath  bool
}

// ParseFilter reads a --filter value.
func ParseFilter(text string) (Filter, error) {
	f := Filter{Text: text}
	rest := text
	rest, f.Exclude = strings.CutPrefix(rest, "!")
	rest, f.Dependents = strings.CutPrefix(rest, "...")
	rest, f.Dependencies = strings.CutSuffix(rest, "...")
	if rest == "" {
		return f, fmt.Errorf("the filter %q names no member", text)
	}
	f.byPath = rest == "." || rest == ".." || strings.HasPrefix(rest, "./") || strings.HasPrefix(rest, "../")
	f.pattern = rest
	if !f.byPath {
		f.pattern = strings.ToLower(rest)
		if _, err := path.Match(f.pattern, ""); err != nil {
			return f, fmt.Errorf("the filter %q is not a valid pattern", text)
		}
	}
	return f, nil
}

// Select returns the members the filters choose, in path order: every member when no filter adds any,
// then the union of the adding filters minus the excluding ones. cwd anchors path filters. A filter that
// matches no member is an error.
func (ws *Workspace) Select(filters []Filter, cwd string) ([]*Member, error) {
	chosen := map[*Member]bool{}
	adds := false
	for _, f := range filters {
		if !f.Exclude {
			adds = true
		}
	}
	if !adds {
		for _, m := range ws.Members {
			chosen[m] = true
		}
	}
	for _, exclude := range []bool{false, true} {
		for _, f := range filters {
			if f.Exclude != exclude {
				continue
			}
			matched, err := ws.match(f, cwd)
			if err != nil {
				return nil, err
			}
			if len(matched) == 0 {
				return nil, fmt.Errorf("the filter %q matches no member", f.Text)
			}
			for _, m := range ws.closure(f, matched) {
				chosen[m] = !exclude
			}
		}
	}
	var selected []*Member
	for _, m := range ws.Members {
		if chosen[m] {
			selected = append(selected, m)
		}
	}
	return selected, nil
}

// match is the members a filter names, before its closures.
func (ws *Workspace) match(f Filter, cwd string) ([]*Member, error) {
	var matched []*Member
	if !f.byPath {
		for _, m := range ws.Members {
			if ok, _ := path.Match(f.pattern, m.Name); ok {
				matched = append(matched, m)
			}
		}
		return matched, nil
	}
	absolute := filepath.Join(cwd, filepath.FromSlash(f.pattern))
	rel, err := filepath.Rel(ws.Root, absolute)
	if err != nil || !filepath.IsLocal(rel) && rel != "." {
		return nil, fmt.Errorf("the filter %q points outside the workspace", f.Text)
	}
	for _, m := range ws.Members {
		if matchPath(filepath.ToSlash(rel), m.Path) {
			matched = append(matched, m)
		}
	}
	return matched, nil
}

// closure adds what the filter's "..." asks for to the matched members.
func (ws *Workspace) closure(f Filter, matched []*Member) []*Member {
	seen := map[*Member]bool{}
	var all []*Member
	var add func(m *Member, follow bool)
	add = func(m *Member, follow bool) {
		if seen[m] {
			return
		}
		seen[m] = true
		all = append(all, m)
		if !follow {
			return
		}
		if f.Dependencies {
			for _, name := range m.Dependencies {
				add(ws.byName[name], true)
			}
		}
		if f.Dependents {
			for _, user := range ws.Dependents(m) {
				add(user, true)
			}
		}
	}
	for _, m := range matched {
		add(m, f.Dependencies || f.Dependents)
	}
	return all
}
