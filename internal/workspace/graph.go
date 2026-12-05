package workspace

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// pathRepositories are the url settings of a member's path repositories, as written.
func (m *Member) pathRepositories() []phpjson.Value {
	repositories, ok := m.manifest.Get("repositories")
	if !ok || repositories.Kind != '[' && repositories.Kind != '{' {
		return nil
	}
	var found []phpjson.Value
	for _, repository := range repositories.Values {
		kind, _ := repository.Get("type")
		if repository.Kind == '{' && kind.Kind == '"' && kind.Text == "path" {
			found = append(found, repository)
		}
	}
	return found
}

// pathTargets are the folders the member's path repositories reach, real paths, with their globs
// expanded as Composer expands them from the member's folder.
func (m *Member) pathTargets() []string {
	var targets []string
	env := composerconfig.Env(os.LookupEnv)
	for _, repository := range m.pathRepositories() {
		url, _ := repository.Get("url")
		if url.Kind != '"' {
			continue
		}
		expanded, err := env.ExpandPath(url.Text)
		if err != nil {
			continue
		}
		if !filepath.IsAbs(expanded) {
			expanded = filepath.Join(m.Dir, expanded)
		}
		for _, match := range fsutil.GlobDirs(expanded) {
			if real, ok := fsutil.Realpath(match); ok {
				targets = append(targets, real)
			}
		}
	}
	return dedupe(targets)
}

// link finds each member's local dependencies: a member it requires by name that one of its path
// repositories reaches. A name match alone comes from a registry and is no dependency.
func (ws *Workspace) link() {
	byDir := map[string]*Member{}
	for _, m := range ws.Members {
		if real, ok := fsutil.Realpath(m.Dir); ok {
			byDir[real] = m
		}
	}
	for _, m := range ws.Members {
		for _, target := range m.pathTargets() {
			local, ok := byDir[target]
			if !ok || local == m {
				continue
			}
			if _, required := m.Requires[local.Name]; required {
				m.Dependencies = append(m.Dependencies, local.Name)
			}
		}
		m.Dependencies = dedupe(m.Dependencies)
	}
}

// Dependents are the members that use m locally, in path order.
func (ws *Workspace) Dependents(m *Member) []*Member {
	var users []*Member
	for _, other := range ws.Members {
		if slices.Contains(other.Dependencies, m.Name) {
			users = append(users, other)
		}
	}
	return users
}

// Cycles are the groups of members that depend on each other, each in path order, the groups ordered
// by their first member.
func (ws *Workspace) Cycles() [][]*Member {
	var cycles [][]*Member
	for _, group := range ws.components() {
		if len(group) > 1 {
			cycles = append(cycles, group)
		}
	}
	return cycles
}

// components are Tarjan's strongly connected components of the dependency graph, each in path order.
func (ws *Workspace) components() [][]*Member {
	index := map[*Member]int{}
	low := map[*Member]int{}
	onStack := map[*Member]bool{}
	var stack []*Member
	var groups [][]*Member
	next := 0
	var visit func(m *Member)
	visit = func(m *Member) {
		index[m], low[m] = next, next
		next++
		stack = append(stack, m)
		onStack[m] = true
		for _, name := range m.Dependencies {
			dep := ws.byName[name]
			if _, seen := index[dep]; !seen {
				visit(dep)
				low[m] = min(low[m], low[dep])
			} else if onStack[dep] {
				low[m] = min(low[m], index[dep])
			}
		}
		if low[m] != index[m] {
			return
		}
		var group []*Member
		for {
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			onStack[top] = false
			group = append(group, top)
			if top == m {
				break
			}
		}
		slices.SortFunc(group, byPath)
		groups = append(groups, group)
	}
	for _, m := range ws.Members {
		if _, seen := index[m]; !seen {
			visit(m)
		}
	}
	slices.SortFunc(groups, func(a, b []*Member) int { return byPath(a[0], b[0]) })
	return groups
}

func byPath(a, b *Member) int { return comparePaths(a.Path, b.Path) }

// Order puts the selected members in run order: a member after the selected members it depends on,
// ties by path, and the members of a cycle one after another in path order.
func (ws *Workspace) Order(selected []*Member) []*Member {
	chosen := map[*Member]bool{}
	for _, m := range selected {
		chosen[m] = true
	}
	groups := ws.components()
	groupOf := map[*Member]int{}
	for i, group := range groups {
		for _, m := range group {
			groupOf[m] = i
		}
	}
	waiting := make([]map[int]bool, len(groups))
	for i, group := range groups {
		waiting[i] = map[int]bool{}
		for _, m := range group {
			for _, name := range m.Dependencies {
				if dep := groupOf[ws.byName[name]]; dep != i {
					waiting[i][dep] = true
				}
			}
		}
	}
	var order []*Member
	done := make([]bool, len(groups))
	for range groups {
		for i := range groups {
			if done[i] || len(waiting[i]) > 0 {
				continue
			}
			done[i] = true
			for _, m := range groups[i] {
				if chosen[m] {
					order = append(order, m)
				}
			}
			for j := range waiting {
				delete(waiting[j], i)
			}
			break
		}
	}
	return order
}

// CycleText names a cycle's members for messages: "a → b → a".
func CycleText(cycle []*Member) string {
	names := make([]string, 0, len(cycle)+1)
	for _, m := range cycle {
		names = append(names, m.Name)
	}
	return strings.Join(append(names, cycle[0].Name), " → ")
}
