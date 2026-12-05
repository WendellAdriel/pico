package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// tree writes files under a new temporary root; a value names the file's content.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func paths(members []*Member) []string {
	var out []string
	for _, m := range members {
		out = append(out, m.Path)
	}
	return out
}

func messages(problems []Problem) string {
	var out []string
	for _, p := range problems {
		kind := "warning"
		if p.Error {
			kind = "error"
		}
		out = append(out, kind+": "+p.Message)
	}
	return strings.Join(out, "\n")
}

// shop is a workspace with an application at the root, two apps and libraries, one excluded, plus
// folders discovery must skip.
func shop(t *testing.T) string {
	return tree(t, map[string]string{
		"pico.config.yaml":                    "workspace: ['!packages/legacy', apps/*, packages/**, tools/*]\n",
		"composer.json":                       `{"name": "acme/shop", "require": {"acme/lib": "@dev"}, "repositories": [{"type": "path", "url": "packages/*"}]}`,
		"apps/api/composer.json":              `{"name": "Acme/API", "require": {"acme/lib": "@dev"}, "repositories": [{"type": "path", "url": "../../packages/*"}]}`,
		"apps/admin/pico.yaml":                "name: acme/admin\ndev-dependencies:\n  acme/lib: \"@dev\"\nrepositories:\n  - {type: path, url: ../../packages/lib}\n",
		"apps/docs/README.md":                 "no manifest",
		"packages/lib/composer.json":          `{"name": "acme/lib"}`,
		"packages/nested/util/composer.json":  `{}`,
		"packages/legacy/composer.json":       `{"name": "acme/legacy"}`,
		"packages/lib/vendor/x/composer.json": `{"name": "x/vendored"}`,
		"packages/.hidden/composer.json":      `{"name": "x/hidden"}`,
	})
}

func TestLoadDiscoversMembersInPathOrder(t *testing.T) {
	root := shop(t)
	ws, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".", "apps/admin", "apps/api", "packages/lib", "packages/nested/util"}
	if got := paths(ws.Members); !slices.Equal(got, want) {
		t.Errorf("members %v, want %v", got, want)
	}
	// A nameless member is named by its path; names compare lowercased; pico.yaml is read in memory.
	if m, ok := ws.Member("packages/nested/util"); !ok || m.Name != "packages/nested/util" {
		t.Errorf("nameless member: %v", m)
	}
	if _, ok := ws.Member("acme/api"); !ok {
		t.Error("acme/api not found by its lowercased name")
	}
	if _, err := os.Stat(filepath.Join(root, "apps/admin/composer.json")); err == nil {
		t.Error("reading a pico.yaml member wrote composer.json")
	}
	if got := messages(ws.Problems); got != `warning: The workspace entry "tools/*" matches no folder with a composer.json or pico.yaml.` {
		t.Errorf("problems:\n%s", got)
	}
}

func TestRootIsAMemberOnlyWithItsOwnManifest(t *testing.T) {
	root := tree(t, map[string]string{
		"pico.config.yaml":       "workspace: [apps/*]\n",
		"apps/api/composer.json": `{"name": "acme/api"}`,
	})
	ws, err := Load(root)
	if err != nil || !slices.Equal(paths(ws.Members), []string{"apps/api"}) {
		t.Fatalf("members %v, %v", paths(ws.Members), err)
	}
}

func TestDuplicateNamesAndEscapingGlobsAreErrors(t *testing.T) {
	root := tree(t, map[string]string{
		"pico.config.yaml":         "workspace: [apps/*, legacy/*, ../other/*, /abs/*]\n",
		"apps/api/composer.json":   `{"name": "acme/api"}`,
		"legacy/api/composer.json": `{"name": "ACME/api"}`,
	})
	ws, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	got := messages(ws.Errors())
	for _, want := range []string{
		"error: apps/api and legacy/api are both named acme/api.",
		`error: The workspace entry "../other/*" must stay inside the workspace root`,
		`error: The workspace entry "/abs/*" must stay inside the workspace root`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if !slices.Equal(paths(ws.Members), []string{"apps/api"}) {
		t.Errorf("members %v", paths(ws.Members))
	}
	// A member's broken pico.config.yaml is an error on that member, not a workspace that fails to load.
	if err := os.WriteFile(filepath.Join(root, "apps/api", "pico.config.yaml"), []byte("workspace: nope\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ws, err = Load(root)
	if err != nil || !strings.Contains(messages(ws.Errors()), "In apps/api: pico.config.yaml: line 1: workspace must be a list") || len(ws.Members) != 1 {
		t.Errorf("broken member settings: %v, %v\n%s", paths(ws.Members), err, messages(ws.Errors()))
	}
}

func TestFindUsesTheNearestRootThatOwnsTheFolder(t *testing.T) {
	root := tree(t, map[string]string{
		"pico.config.yaml":                   "workspace: [apps/*]\n",
		"apps/api/composer.json":             `{"name": "acme/api"}`,
		"apps/api/src/Http/Kernel.php":       "<?php",
		"apps/suite/composer.json":           `{"name": "acme/suite"}`,
		"apps/suite/pico.config.yaml":        "workspace: [modules/*]\n",
		"apps/suite/modules/a/composer.json": `{"name": "acme/a"}`,
		"scratch/notes.txt":                  "",
	})
	for dir, want := range map[string]string{
		".":                    root,
		"apps/api/src/Http":    root,
		"apps/suite":           filepath.Join(root, "apps/suite"),
		"apps/suite/modules/a": filepath.Join(root, "apps/suite"),
	} {
		ws, err := Find(filepath.Join(root, dir))
		if err != nil || ws.Root != want {
			t.Errorf("Find(%s) = %v, %v; want root %s", dir, ws, err, want)
		}
	}
	if _, err := Find(filepath.Join(root, "scratch")); !errors.Is(err, ErrNoWorkspace) {
		t.Errorf("a folder in no member: %v", err)
	}
	// From the outer root the nested list expands, and its root counts once.
	ws, _ := Load(root)
	if want := []string{"apps/api", "apps/suite", "apps/suite/modules/a"}; !slices.Equal(paths(ws.Members), want) {
		t.Errorf("outer members %v, want %v", paths(ws.Members), want)
	}
}

func TestDependenciesNeedARequirementAndAPathRepository(t *testing.T) {
	ws, err := Load(shop(t))
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string][]string{
		".":            {"acme/lib"},
		"apps/api":     {"acme/lib"},
		"apps/admin":   {"acme/lib"},
		"packages/lib": nil,
	} {
		m, _ := ws.Member(map[string]string{".": "acme/shop", "apps/api": "acme/api", "apps/admin": "acme/admin", "packages/lib": "acme/lib"}[path])
		if !slices.Equal(m.Dependencies, want) {
			t.Errorf("%s depends on %v, want %v", path, m.Dependencies, want)
		}
	}
	// A name match without a path repository is a registry package, not a dependency.
	root := tree(t, map[string]string{
		"pico.config.yaml":           "workspace: [apps/*, packages/*]\n",
		"apps/api/composer.json":     `{"name": "acme/api", "require": {"acme/lib": "^1.0"}}`,
		"packages/lib/composer.json": `{"name": "acme/lib"}`,
	})
	ws, _ = Load(root)
	if api, _ := ws.Member("acme/api"); len(api.Dependencies) != 0 {
		t.Errorf("registry requirement became a dependency: %v", api.Dependencies)
	}
	got := messages(ws.Check(context.Background(), nil))
	if !strings.Contains(got, "warning: apps/api requires acme/lib, which comes from a registry, not packages/lib.") {
		t.Errorf("check:\n%s", got)
	}
}

// graph builds a workspace where each member path names its dependencies.
func graph(t *testing.T, deps map[string][]string) *Workspace {
	t.Helper()
	files := map[string]string{"pico.config.yaml": "workspace: [m/*]\n"}
	for name, uses := range deps {
		var require, repos []string
		for _, dep := range uses {
			require = append(require, `"acme/`+dep+`": "@dev"`)
			repos = append(repos, `{"type": "path", "url": "../`+dep+`"}`)
		}
		files["m/"+name+"/composer.json"] = `{"name": "acme/` + name + `", "require": {` + strings.Join(require, ",") +
			`}, "repositories": [` + strings.Join(repos, ",") + `]}`
	}
	ws, err := Load(tree(t, files))
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

func TestOrderRunsDependenciesFirstAndCyclesInPathOrder(t *testing.T) {
	ws := graph(t, map[string][]string{
		"a": {"z"}, "b": nil, "c": {"d"}, "d": {"c", "b"}, "z": nil,
	})
	if got, want := paths(ws.Order(ws.Members)), []string{"m/b", "m/c", "m/d", "m/z", "m/a"}; !slices.Equal(got, want) {
		t.Errorf("order %v, want %v", got, want)
	}
	cycles := ws.Cycles()
	if len(cycles) != 1 || CycleText(cycles[0]) != "acme/c → acme/d → acme/c" {
		t.Errorf("cycles %v", cycles)
	}
	if got := messages(ws.Check(context.Background(), nil)); !strings.Contains(got, "depend on each other: acme/c → acme/d → acme/c") {
		t.Errorf("check:\n%s", got)
	}
}

func TestFiltersSelectByNamePathAndClosure(t *testing.T) {
	ws := graph(t, map[string][]string{
		"api": {"lib"}, "admin": {"lib"}, "lib": {"core"}, "core": nil, "web": nil,
	})
	cwd := filepath.Join(ws.Root, "m")
	for _, tc := range []struct {
		filters []string
		want    []string
	}{
		{nil, []string{"m/admin", "m/api", "m/core", "m/lib", "m/web"}},
		{[]string{"acme/api"}, []string{"m/api"}},
		{[]string{"ACME/a*"}, []string{"m/admin", "m/api"}},
		{[]string{"acme/api..."}, []string{"m/api", "m/core", "m/lib"}},
		{[]string{"...acme/lib"}, []string{"m/admin", "m/api", "m/lib"}},
		{[]string{"...acme/core", "!acme/admin"}, []string{"m/api", "m/core", "m/lib"}},
		{[]string{"!acme/web"}, []string{"m/admin", "m/api", "m/core", "m/lib"}},
		{[]string{"!acme/admin", "./a*"}, []string{"m/api"}},
		{[]string{"../m/web"}, []string{"m/web"}},
	} {
		var filters []Filter
		for _, text := range tc.filters {
			f, err := ParseFilter(text)
			if err != nil {
				t.Fatal(err)
			}
			filters = append(filters, f)
		}
		selected, err := ws.Select(filters, cwd)
		if err != nil || !slices.Equal(paths(selected), tc.want) {
			t.Errorf("%v selects %v, %v; want %v", tc.filters, paths(selected), err, tc.want)
		}
	}
	for _, text := range []string{"acme/nothing", "./nothing", "../../../elsewhere"} {
		f, _ := ParseFilter(text)
		if _, err := ws.Select([]Filter{f}, cwd); err == nil {
			t.Errorf("%s selected members", text)
		}
	}
	if _, err := ParseFilter("..."); err == nil {
		t.Error(`"..." parsed`)
	}
}

func TestCheckWarnsWhenTheLocalVersionMissesTheConstraint(t *testing.T) {
	root := tree(t, map[string]string{
		"pico.config.yaml":           "workspace: [apps/*, packages/*]\n",
		"apps/api/composer.json":     `{"name": "acme/api", "require": {"acme/lib": "^1.2"}, "repositories": [{"type": "path", "url": "../../packages/*"}]}`,
		"apps/admin/composer.json":   `{"name": "acme/admin", "require": {"acme/lib": "^1.2"}, "repositories": [{"type": "path", "url": "../../packages/lib", "options": {"versions": {"acme/lib": "1.2.3"}}}]}`,
		"apps/web/composer.json":     `{"name": "acme/web", "repositories": [{"type": "path", "url": "../../legacy"}]}`,
		"packages/lib/composer.json": `{"name": "acme/lib"}`,
		"legacy/composer.json":       `{"name": "acme/legacy"}`,
	})
	ws, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	got := messages(ws.Check(context.Background(), []string{"COMPOSER_ROOT_VERSION=1.2.0", "PATH=" + os.Getenv("PATH")}))
	want := "warning: apps/api requires acme/lib ^1.2, which packages/lib (dev-main) does not satisfy.\n" +
		"warning: apps/web has a path repository to legacy, which is not a workspace member."
	if got != want {
		t.Errorf("check:\n%s\nwant:\n%s", got, want)
	}
}
