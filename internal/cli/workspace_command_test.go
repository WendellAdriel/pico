package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// workspaceTree is a workspace without a root manifest: two apps using a library through path
// repositories, and a tool that uses nothing.
func workspaceTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range map[string]string{
		"pico.config.yaml":           "workspace: [apps/*, packages/*]\n",
		"apps/api/composer.json":     `{"name": "acme/api", "require": {"acme/lib": "@dev"}, "repositories": [{"type": "path", "url": "../../packages/*"}]}`,
		"apps/admin/composer.json":   `{"name": "acme/admin", "require": {"acme/lib": "@dev"}, "repositories": [{"type": "path", "url": "../../packages/lib"}]}`,
		"packages/lib/composer.json": `{"name": "acme/lib"}`,
		"packages/tool/pico.yaml":    "name: acme/tool\n",
	} {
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

func TestWorkspaceListsMembers(t *testing.T) {
	root := workspaceTree(t)
	// Run from inside a member: the workspace is found above it, and no parent-project question is asked.
	r := runApp(t, []string{"ws", "list"}, inDir(filepath.Join(root, "apps/api")))
	want := "acme/admin apps/admin acme/lib\nacme/api apps/api acme/lib\nacme/lib packages/lib\nacme/tool packages/tool\n"
	if r.code != 0 || r.stdout != want || r.stderr != "" {
		t.Fatalf("code %d, stdout:\n%s\nstderr:\n%s", r.code, r.stdout, r.stderr)
	}

	// Application options, such as the negated --no-ansi, may stand before or after the workspace command.
	for _, args := range [][]string{{"--no-ansi", "ws", "list"}, {"ws", "--no-ansi", "list"}} {
		if r := runApp(t, args, inDir(root), withTerminals(), withEnv("TERM", "xterm-256color")); r.code != 0 || r.stdout != want {
			t.Errorf("%v: code %d, stdout:\n%s\nstderr:\n%s", args, r.code, r.stdout, r.stderr)
		}
	}

	r = runApp(t, []string{"workspace", "list", "--format=json"}, inDir(root))
	var out struct {
		Root    string
		Members []struct {
			Name, Path   string
			Dependencies []string
		}
	}
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil || r.code != 0 {
		t.Fatalf("code %d, %v:\n%s", r.code, err, r.stdout)
	}
	if out.Root != root || len(out.Members) != 4 || out.Members[1].Name != "acme/api" || strings.Join(out.Members[1].Dependencies, ",") != "acme/lib" ||
		out.Members[3].Dependencies == nil {
		t.Errorf("json: %+v", out)
	}

	r = runApp(t, []string{"ws", "list"}, inDir(root), withTerminals(), withEnv("TERM", "xterm-256color"), withEnv("COLUMNS", "100"))
	drawn := ansi.Strip(r.stdout)
	for _, line := range []string{"pico  ws list  ", "Members · 4", "acme/api    apps/api       uses acme/lib", "4 members  ·  2 local dependencies"} {
		if !strings.Contains(drawn, line) {
			t.Errorf("drawn list lacks %q:\n%s", line, drawn)
		}
	}
}

func TestWorkspaceValidateFailsOnlyOnErrors(t *testing.T) {
	root := workspaceTree(t)
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("apps/admin/composer.json", `{"name": "acme/admin", "require": {"acme/lib": "^1.2"}, "repositories": [{"type": "path", "url": "../../packages/lib"}]}`)
	r := runApp(t, []string{"ws", "validate"}, inDir(root))
	want := "Warning: apps/admin requires acme/lib ^1.2, which packages/lib (dev-main) does not satisfy.\n4 members, 0 errors, 1 warning\n"
	if r.code != 0 || r.stdout != want {
		t.Fatalf("code %d, stdout:\n%s\nstderr:\n%s", r.code, r.stdout, r.stderr)
	}
	// options.versions gives the local package the version the constraint needs.
	write("apps/admin/composer.json", `{"name": "acme/admin", "require": {"acme/lib": "^1.2"}, "repositories": [{"type": "path", "url": "../../packages/lib", "options": {"versions": {"acme/lib": "1.2.0"}}}]}`)
	if r := runApp(t, []string{"ws", "validate"}, inDir(root)); r.code != 0 || r.stdout != "4 members, 0 errors, 0 warnings\n" {
		t.Errorf("with options.versions: code %d\n%s", r.code, r.stdout)
	}
	write("packages/tool/pico.yaml", "name: acme/api\n")
	r = runApp(t, []string{"ws", "validate"}, inDir(root))
	if r.code != 1 || !strings.Contains(r.stdout, "Error: apps/api and packages/tool are both named acme/api.") {
		t.Errorf("duplicate name: code %d\n%s", r.code, r.stdout)
	}
	// The plan stops on the same error.
	if r := runApp(t, []string{"ws", "--plan", "install"}, inDir(root)); r.code != 1 || !strings.Contains(r.stderr, "both named acme/api") {
		t.Errorf("plan with an error: code %d\n%s", r.code, r.stderr)
	}
}

func TestWorkspacePlanKeepsTheMemberCommandAsGiven(t *testing.T) {
	root := workspaceTree(t)
	r := runApp(t, []string{"ws", "--filter", "acme/api...", "--jobs=2", "--plan", "install", "--dry-run", "--filter"}, inDir(filepath.Join(root, "apps/api")))
	want := "1 packages/lib acme/lib: pico install --dry-run --filter\n2 apps/api acme/api: pico install --dry-run --filter\n"
	if r.code != 0 || r.stdout != want {
		t.Fatalf("code %d, stdout:\n%s\nstderr:\n%s", r.code, r.stdout, r.stderr)
	}
	// Words a shell would split are quoted, so the plan shows the command each member gets.
	r = runApp(t, []string{"ws", "--plan", "--filter", "acme/lib", "run-script", "test", "--", "a b", "--x=it's"}, inDir(root))
	if r.code != 0 || r.stdout != `1 packages/lib acme/lib: pico run-script test -- 'a b' --x='it'\''s'`+"\n" {
		t.Errorf("quoted plan: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	// Path filters start from the working directory; ! leaves members out wherever it stands.
	r = runApp(t, []string{"ws", "--filter", "!acme/admin", "--filter", "../*", "--plan", "dumpautoload"}, inDir(filepath.Join(root, "apps/api")))
	if r.code != 0 || r.stdout != "1 apps/api acme/api: pico dumpautoload\n" {
		t.Errorf("path filter: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	r = runApp(t, []string{"ws", "--filter", "acme/api...", "--jobs", "3", "--plan", "install", "--no-dev"}, inDir(root), withTerminals(), withEnv("TERM", "xterm-256color"), withEnv("COLUMNS", "100"))
	drawn := ansi.Strip(r.stdout)
	for _, line := range []string{"pico  ws install  --plan · 2 of 4 members · 3 jobs", "1  packages/lib  acme/lib  pico install --no-dev", "2 members  ·  nothing ran"} {
		if r.code != 0 || !strings.Contains(drawn, line) {
			t.Errorf("drawn plan lacks %q:\n%s", line, drawn)
		}
	}
}

func TestWorkspaceRejectsWhatItCannotDo(t *testing.T) {
	root := workspaceTree(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"ws"}, "Not enough arguments"},
		{[]string{"ws", "require", "x/y"}, `pico workspace cannot run "require"`},
		{[]string{"ws", "validate", "--strict"}, `validate takes no arguments yet`},
		{[]string{"ws", "--bogus", "list"}, `The "--bogus" option does not exist`},
		{[]string{"--bogus", "ws", "list"}, `The "--bogus" option does not exist`},
		{[]string{"ws", "--jobs", "0", "--plan", "install"}, "--jobs takes a positive number"},
		{[]string{"ws", "--filter", "acme/none", "--plan", "install"}, `The filter "acme/none" matches no member`},
		// Running members waits for 14.2; the card points to --plan.
		{[]string{"ws", "install"}, "Running commands across members is not available yet. Use --plan to see the plan."},
	} {
		r := runApp(t, tc.args, inDir(root))
		if r.code != 1 || !strings.Contains(r.stderr, tc.want) {
			t.Errorf("%v: code %d, stderr:\n%s", tc.args, r.code, r.stderr)
		}
	}
	r := runApp(t, []string{"ws", "list"}, inDir(t.TempDir()))
	if r.code != 1 || !strings.Contains(r.stderr, "No workspace here") {
		t.Errorf("outside a workspace: code %d\n%s", r.code, r.stderr)
	}
	// Inside a member dropped for a broken manifest, the workspace is still found and reports it.
	if err := os.WriteFile(filepath.Join(root, "packages/lib/composer.json"), []byte(`{"name": `), 0o644); err != nil {
		t.Fatal(err)
	}
	r = runApp(t, []string{"ws", "--plan", "install"}, inDir(filepath.Join(root, "packages/lib")))
	if r.code != 1 || !strings.Contains(r.stderr, `"packages/lib/composer.json" does not contain valid JSON`) {
		t.Errorf("inside a broken member: code %d\n%s", r.code, r.stderr)
	}
}
