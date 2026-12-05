package workspace

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/version"
)

// Check returns the workspace's problems plus the warnings validate reports: a member required by name
// with no path repository to it, a constraint the local member's version cannot satisfy, a path
// repository reaching a folder that is not a member, and cycles. Versions are guessed as Composer's path
// repository guesses them, without COMPOSER_ROOT_VERSION (decision 3).
func (ws *Workspace) Check(ctx context.Context, environ []string) []Problem {
	problems := slices.Clone(ws.Problems)
	environ = slices.DeleteFunc(slices.Clone(environ), func(entry string) bool {
		return strings.HasPrefix(entry, "COMPOSER_ROOT_VERSION=")
	})
	members := map[string]*Member{}
	for _, m := range ws.Members {
		if real, ok := fsutil.Realpath(m.Dir); ok {
			members[real] = m
		}
	}
	repos := map[string]*repository.Path{}
	for _, m := range ws.Members {
		for _, target := range m.pathTargets() {
			if _, ok := members[target]; !ok && hasManifest(target) {
				problems = append(problems, Problem{Title: m.Name + " reaches a folder outside the workspace", Message: fmt.Sprintf(
					"%s has a path repository to %s, which is not a workspace member.", m.shownPath(), ws.shown(target))})
			}
		}
		for _, name := range sortedKeys(m.Requires) {
			local, ok := ws.byName[name]
			if !ok || local == m {
				continue
			}
			if !slices.Contains(m.Dependencies, name) {
				problems = append(problems, Problem{Title: m.Name + " requires " + name + " from a registry", Message: fmt.Sprintf(
					"%s requires %s, which comes from a registry, not %s.", m.shownPath(), name, local.localPath())})
				continue
			}
			if found, ok := m.localVersion(ctx, environ, repos, local, m.Requires[name]); !ok && found != "" {
				problems = append(problems, Problem{Title: m.Name + " can't use the local " + name, Message: fmt.Sprintf(
					"%s requires %s %s, which %s (%s) does not satisfy.", m.shownPath(), name, m.Requires[name], local.localPath(), found)})
			}
		}
	}
	for _, cycle := range ws.Cycles() {
		problems = append(problems, Problem{Title: "Members depend on each other", Message: fmt.Sprintf(
			"These members depend on each other: %s. They run one after another in path order.", CycleText(cycle))})
	}
	return problems
}

// localVersion loads local through m's path repositories, as Composer would, and reports its pretty
// version and whether one of its versions satisfies constraint. found is "" when it could not be loaded.
// repos keeps each repository loaded once per check, by its resolved URL and options, since a glob
// repository reads and guesses the version of every folder it matches.
func (m *Member) localVersion(ctx context.Context, environ []string, repos map[string]*repository.Path, local *Member, constraint string) (found string, ok bool) {
	parsed, err := version.ParseConstraints(constraint)
	if err != nil {
		return "", false
	}
	decoded, err := phpjson.DecodeString(string(m.data), true)
	if err != nil {
		return "", false
	}
	repositories, _ := phpjson.Path(decoded, "repositories").(*phpjson.Array)
	if repositories == nil {
		return "", false
	}
	env := composerconfig.Env(func(name string) (string, bool) { return gitutil.LookupEnv(environ, name) })
	for _, value := range repositories.Values() {
		config, isArray := value.(*phpjson.Array)
		if !isArray || phpjson.ToString(phpjson.Path(config, "type")) != "path" {
			continue
		}
		url, err := env.ExpandPath(phpjson.ToString(phpjson.Path(config, "url")))
		if err != nil {
			continue
		}
		if !filepath.IsAbs(url) {
			url = filepath.Join(m.Dir, url)
		}
		config = config.DeepClone()
		config.SetString("url", url)
		key := phpjson.Serialize(config)
		repo, loaded := repos[key]
		if !loaded {
			if repo, err = repository.NewPath(ctx, config, nil, environ); err != nil {
				continue
			}
			repos[key] = repo
		}
		pkgs, err := repo.FindPackages(local.Name, nil)
		if err != nil || len(pkgs) == 0 {
			continue
		}
		for _, pkg := range pkgs {
			found = pkg.PrettyVersion()
			if parsed.Matches(version.NewSingle(version.OpEQ, pkg.Version())) {
				return found, true
			}
		}
		return found, false
	}
	return "", false
}

// shown is a folder relative to the root for messages, or as it is when outside.
func (ws *Workspace) shown(dir string) string {
	root, ok := fsutil.Realpath(ws.Root)
	if !ok {
		root = ws.Root
	}
	if rel, err := filepath.Rel(root, dir); err == nil && filepath.IsLocal(rel) {
		return filepath.ToSlash(rel)
	}
	return dir
}

// shownPath is the member's path in messages, where the root itself is named. Paths stay as written;
// only the root's name starts a sentence with a capital.
func (m *Member) shownPath() string {
	if m.Path == "." {
		return "The root project"
	}
	return m.Path
}

// localPath is shownPath in the middle of a sentence.
func (m *Member) localPath() string {
	if m.Path == "." {
		return "the root project"
	}
	return m.Path
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
