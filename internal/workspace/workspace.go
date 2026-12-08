// Package workspace finds the projects of a Pico workspace: the root pico.config.yaml that lists them,
// each member's manifest, and the local dependencies between members through path repositories. Every
// member stays a plain project with its own lock (decision 0002); the root only lists them.
package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/manifest"
	"github.com/WendellAdriel/pico/internal/manifestname"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/picoconfig"
)

// ErrNoWorkspace is returned by Find when no pico.config.yaml above the folder lists members.
var ErrNoWorkspace = errors.New("no workspace here")

// Member is one project of the workspace.
type Member struct {
	// Name is the manifest's name, lowercased, or the member's path when it has none.
	Name string
	// Path is the member's folder relative to the root, with slashes; "." is the root itself.
	Path string
	// Dir is the member's absolute folder.
	Dir string
	// Requires maps each required package name, lowercased, to its constraint, require-dev included.
	Requires map[string]string
	// Dependencies are the members this one uses through a path repository, by name, sorted.
	Dependencies []string
	// manifest is the member's composer.json data, and data the same as JSON text.
	manifest phpjson.Value
	data     []byte
}

// Problem is something wrong with the workspace. Errors stop commands; warnings are reported only.
type Problem struct {
	Error bool
	// Title is the problem in a few words, for a card; Message is the full sentence.
	Title   string
	Message string
}

// Workspace is a root and its members, in path order.
type Workspace struct {
	Root     string
	Members  []*Member
	Problems []Problem
	byName   map[string]*Member
	// folders are every discovered member folder, absolute, those dropped for a problem included, so a
	// command run inside one still finds the workspace and reports the problem.
	folders []string
}

// Find walks up from dir to the nearest pico.config.yaml with a workspace list whose root is dir or
// contains dir inside one of its members, and loads that workspace.
func Find(dir string) (*Workspace, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	for candidate := dir; ; candidate = filepath.Dir(candidate) {
		globs, err := memberGlobs(candidate)
		if err != nil {
			return nil, err
		}
		if len(globs) > 0 {
			ws, err := Load(candidate)
			if err != nil {
				return nil, err
			}
			if candidate == dir || ws.inMemberFolder(dir) {
				return ws, nil
			}
		}
		if filepath.Dir(candidate) == candidate {
			return nil, ErrNoWorkspace
		}
	}
}

// memberGlobs is the workspace list of dir/pico.config.yaml, or nil without one.
func memberGlobs(dir string) ([]string, error) {
	if _, err := os.Stat(filepath.Join(dir, picoconfig.FileName)); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	settings, err := picoconfig.Load(dir)
	return settings.Workspace, err
}

// Load reads the workspace whose pico.config.yaml is in root.
func Load(root string) (*Workspace, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	ws := &Workspace{Root: root, byName: map[string]*Member{}}
	paths, err := ws.discover(".", map[string]bool{})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(paths, comparePaths)
	for _, rel := range paths {
		ws.folders = append(ws.folders, filepath.Join(root, filepath.FromSlash(rel)))
		member, err := readMember(root, rel)
		if err != nil {
			ws.Problems = append(ws.Problems, Problem{Error: true, Title: "Can't read " + rel, Message: err.Error()})
			continue
		}
		if member == nil {
			continue
		}
		if other, taken := ws.byName[member.Name]; taken {
			ws.Problems = append(ws.Problems, Problem{Error: true, Title: "Two members are named " + member.Name,
				Message: fmt.Sprintf("%s and %s are both named %s.", other.Path, rel, member.Name)})
			continue
		}
		ws.byName[member.Name] = member
		ws.Members = append(ws.Members, member)
	}
	ws.link()
	return ws, nil
}

// discover expands the workspace list of the root at rel, and the lists of nested roots among its
// members, returning every folder that may hold a member. seen guards against a root listed twice.
func (ws *Workspace) discover(rel string, seen map[string]bool) ([]string, error) {
	if seen[rel] {
		return nil, nil
	}
	seen[rel] = true
	dir := filepath.Join(ws.Root, filepath.FromSlash(rel))
	globs, err := memberGlobs(dir)
	if err != nil && rel == "." {
		return nil, err
	}
	if err != nil {
		// A member's broken settings concern that member; the rest of the workspace still loads.
		ws.Problems = append(ws.Problems, Problem{Error: true, Title: "Can't read " + joinRel(rel, picoconfig.FileName), Message: "In " + rel + ": " + err.Error()})
	}
	found := map[string]bool{}
	if hasManifest(dir) {
		found[rel] = true
	}
	var include, exclude []string
	for _, glob := range globs {
		pattern, negated := strings.CutPrefix(glob, "!")
		if !checkGlob(pattern) {
			ws.Problems = append(ws.Problems, Problem{Error: true, Title: "The workspace entry " + glob + " leaves the root",
				Message: fmt.Sprintf("The workspace entry %q must stay inside %s: no \"..\" and no absolute paths.", glob, rootName(rel))})
			continue
		}
		if negated {
			exclude = append(exclude, pattern)
		} else {
			include = append(include, pattern)
		}
	}
	for _, glob := range include {
		matched := false
		for _, match := range globDirs(dir, glob) {
			if !hasManifest(filepath.Join(dir, filepath.FromSlash(match))) {
				continue
			}
			matched = true
			if !excluded(exclude, match) {
				found[joinRel(rel, match)] = true
			}
		}
		if !matched {
			ws.Problems = append(ws.Problems, Problem{Title: "The workspace entry " + glob + " matches nothing",
				Message: fmt.Sprintf("The workspace entry %q matches no folder with a composer.json or pico.yaml.", glob)})
		}
	}
	var paths []string
	for path := range found {
		paths = append(paths, path)
		if path == rel {
			continue
		}
		nested, err := ws.discover(path, seen)
		if err != nil {
			return nil, err
		}
		paths = append(paths, nested...)
	}
	return dedupe(paths), nil
}

func excluded(globs []string, rel string) bool {
	for _, glob := range globs {
		if matchPath(glob, rel) {
			return true
		}
	}
	return false
}

func rootName(rel string) string {
	if rel == "." {
		return "the workspace root"
	}
	return rel
}

func joinRel(base, rel string) string {
	switch {
	case base == ".":
		return rel
	case rel == ".":
		return base
	}
	return base + "/" + rel
}

func dedupe(paths []string) []string {
	slices.Sort(paths)
	return slices.Compact(paths)
}

// comparePaths orders members by path, the root first, folder by folder.
func comparePaths(a, b string) int {
	if a == b {
		return 0
	}
	if a == "." {
		return -1
	}
	if b == "." {
		return 1
	}
	return strings.Compare(a+"/", b+"/")
}

func hasManifest(dir string) bool {
	for _, name := range []string{"composer.json", manifestname.DefaultYAML} {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// readMember reads the member at rel. pico.yaml wins over composer.json, as it does for a project, and
// is converted in memory, so reading writes nothing.
func readMember(root, rel string) (*Member, error) {
	dir := filepath.Join(root, filepath.FromSlash(rel))
	file := manifestname.DefaultYAML
	data, err := os.ReadFile(filepath.Join(dir, file)) // #nosec G304 -- a workspace member's manifest.
	if errors.Is(err, fs.ErrNotExist) {
		file = "composer.json"
		data, err = os.ReadFile(filepath.Join(dir, file)) // #nosec G304 -- a workspace member's manifest.
	} else if err == nil {
		data, err = manifest.ToJSON(data)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", joinRel(rel, file), err)
	}
	value, err := phpjson.Parse(data)
	if err != nil {
		// Composer's parser words the error the way every other command reports a broken manifest.
		if _, lintErr := jsonfile.ParseJSON(string(data), joinRel(rel, file)); lintErr != nil {
			return nil, lintErr
		}
		return nil, fmt.Errorf("%s: %w", joinRel(rel, file), err)
	}
	if value.Kind != '{' {
		return nil, fmt.Errorf("%s must hold a JSON object", joinRel(rel, file))
	}
	member := &Member{Path: rel, Dir: dir, Requires: map[string]string{}, manifest: value, data: data}
	if name, ok := value.Get("name"); ok && name.Kind == '"' && name.Text != "" {
		member.Name = strings.ToLower(name.Text)
	} else {
		member.Name = rel
	}
	for _, section := range []string{"require", "require-dev"} {
		links, ok := value.Get(section)
		if !ok || links.Kind != '{' {
			continue
		}
		for i, name := range links.Keys {
			if _, seen := member.Requires[strings.ToLower(name)]; !seen && links.Values[i].Kind == '"' {
				member.Requires[strings.ToLower(name)] = links.Values[i].Text
			}
		}
	}
	return member, nil
}

// Member returns the member with that name.
func (ws *Workspace) Member(name string) (*Member, bool) {
	m, ok := ws.byName[strings.ToLower(name)]
	return m, ok
}

// inMemberFolder reports whether dir is a member's folder or inside one.
func (ws *Workspace) inMemberFolder(dir string) bool {
	for _, folder := range ws.folders {
		if rel, err := filepath.Rel(folder, dir); err == nil && (rel == "." || filepath.IsLocal(rel)) {
			return true
		}
	}
	return false
}

// Errors is the workspace's errors, the problems that stop commands.
func (ws *Workspace) Errors() []Problem {
	var errs []Problem
	for _, p := range ws.Problems {
		if p.Error {
			errs = append(errs, p)
		}
	}
	return errs
}
