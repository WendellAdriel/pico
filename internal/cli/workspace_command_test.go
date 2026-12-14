package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// workspaceTree is a workspace without a root manifest: two apps using a library through path
// repositories, and a tool that uses nothing.
func workspaceTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	// Members that member validate runs pass.
	const valid = `"description": "A member", "license": "MIT", "version": "1.0.0"`
	for name, content := range map[string]string{
		"pico.config.yaml":           "workspace: [apps/*, packages/*]\n",
		"apps/api/composer.json":     `{"name": "acme/api", ` + valid + `, "require": {"acme/lib": "@dev"}, "repositories": [{"type": "path", "url": "../../packages/*"}]}`,
		"apps/admin/composer.json":   `{"name": "acme/admin", ` + valid + `, "require": {"acme/lib": "@dev"}, "repositories": [{"type": "path", "url": "../../packages/lib"}]}`,
		"packages/lib/composer.json": `{"name": "acme/lib", ` + valid + `}`,
		"packages/tool/pico.yaml":    "name: acme/tool\ndescription: A tool\nlicense: MIT\nversion: 1.0.0\n",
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
	write("apps/admin/composer.json", `{"name": "acme/admin", "description": "A member", "license": "MIT", "version": "1.0.0", "require": {"acme/lib": "^1.2"}, "repositories": [{"type": "path", "url": "../../packages/lib"}]}`)
	r := runApp(t, []string{"ws", "validate"}, inDir(root), withChildPico())
	want := "Warning: apps/admin requires acme/lib ^1.2, which packages/lib (1.0.0) does not satisfy.\n4 members, 0 errors, 1 warning\n"
	if r.code != 0 || r.stdout != want {
		t.Fatalf("code %d, stdout:\n%s\nstderr:\n%s", r.code, r.stdout, r.stderr)
	}
	// options.versions gives the local package the version the constraint needs.
	write("apps/admin/composer.json", `{"name": "acme/admin", "description": "A member", "license": "MIT", "version": "1.0.0", "require": {"acme/lib": "^1.2"}, "repositories": [{"type": "path", "url": "../../packages/lib", "options": {"versions": {"acme/lib": "1.2.0"}}}]}`)
	if r := runApp(t, []string{"ws", "validate"}, inDir(root), withChildPico()); r.code != 0 || r.stdout != "4 members, 0 errors, 0 warnings\n" {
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
		{[]string{"ws", "--bogus", "list"}, `The "--bogus" option does not exist`},
		{[]string{"--bogus", "ws", "list"}, `The "--bogus" option does not exist`},
		{[]string{"ws", "--jobs", "0", "--plan", "install"}, "--jobs takes a positive number"},
		{[]string{"ws", "--filter", "acme/none", "--plan", "install"}, `The filter "acme/none" matches no member`},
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

// withChildPico runs members with the test binary standing in for Pico.
func withChildPico() runOption {
	return func(e *Env, vars map[string]string) {
		e.Executable = os.Args[0]
		vars[childPicoEnv] = "1"
		// A coverage build warns on stderr when GOCOVERDIR is unset; the per-test home takes its data.
		if testing.CoverMode() != "" {
			vars["GOCOVERDIR"] = vars["HOME"]
		}
	}
}

// scriptTree is workspaceTree with a script t in each member: the library writes to both streams, the
// api fails with exit 3.
func scriptTree(t *testing.T) string {
	t.Helper()
	root := workspaceTree(t)
	for path, manifest := range map[string]string{
		"apps/api/composer.json":      `{"name": "acme/api", "version": "1.0.0", "require": {"acme/lib": "@dev"}, "repositories": [{"type": "path", "url": "../../packages/*"}], "scripts": {"t": "echo api out; exit 3"}}`,
		"apps/admin/composer.json":    `{"name": "acme/admin", "version": "1.0.0", "require": {"acme/lib": "@dev"}, "repositories": [{"type": "path", "url": "../../packages/lib"}], "scripts": {"t": "echo admin out"}}`,
		"packages/lib/composer.json":  `{"name": "acme/lib", "version": "1.0.0", "scripts": {"t": "echo lib out; echo lib err >&2"}}`,
		"packages/tool/composer.json": `{"name": "acme/tool", "version": "1.0.0", "scripts": {"t": "echo tool out"}}`,
	} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(root, "packages/tool/pico.yaml")); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestWorkspaceRunsTheCommandInEachMember(t *testing.T) {
	root := scriptTree(t)
	r := runApp(t, []string{"ws", "--jobs", "1", "run-script", "t"}, inDir(root), withChildPico())
	// The library runs first; the api fails, so nothing starts after it and the rest is skipped.
	want := regexp.MustCompile(`^> packages/lib \(acme/lib\): pico run-script t\n> echo lib out; echo lib err >&2\nlib err\n< packages/lib: exit 0, [\d.]+ m?s\n` +
		`> apps/admin \(acme/admin\): pico run-script t\n> echo admin out\n< apps/admin: exit 0, [\d.]+ m?s\n` +
		`> apps/api \(acme/api\): pico run-script t\n> echo api out; exit 3\nScript echo api out; exit 3 handling the t event returned with error code 3\n< apps/api: exit 3, [\d.]+ m?s\n` +
		`- packages/tool \(acme/tool\): skipped\n` +
		`Workspace run-script: 2 succeeded, 1 failed, 1 skipped in [\d.]+ m?s\n$`)
	if r.code != 3 || r.stdout != "lib out\nadmin out\napi out\n" || !want.MatchString(r.stderr) {
		t.Fatalf("code %d\nstdout:\n%s\nstderr:\n%s", r.code, r.stdout, r.stderr)
	}

	// With --keep-going the tool still runs. Members run at once, yet each block prints whole, in run order.
	r = runApp(t, []string{"ws", "--keep-going", "--jobs=4", "run", "t"}, inDir(root), withChildPico())
	if r.code != 3 || r.stdout != "lib out\nadmin out\napi out\ntool out\n" {
		t.Errorf("keep going: code %d\nstdout:\n%s\nstderr:\n%s", r.code, r.stdout, r.stderr)
	}
	if !strings.Contains(r.stderr, "Workspace run: 3 succeeded, 1 failed in") {
		t.Errorf("keep going summary:\n%s", r.stderr)
	}

	// A failed library skips only the members that use it.
	if err := os.WriteFile(filepath.Join(root, "packages/lib/composer.json"), []byte(`{"name": "acme/lib", "scripts": {"t": "exit 5"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r = runApp(t, []string{"ws", "--keep-going", "run", "t"}, inDir(root), withChildPico())
	if r.code != 5 || r.stdout != "tool out\n" || !strings.Contains(r.stderr, "- apps/api (acme/api): skipped\n") ||
		!strings.Contains(r.stderr, "Workspace run: 1 succeeded, 1 failed, 2 skipped in") {
		t.Errorf("failed library: code %d\nstdout:\n%s\nstderr:\n%s", r.code, r.stdout, r.stderr)
	}
}

func TestWorkspaceDrawsARowPerMember(t *testing.T) {
	root := scriptTree(t)
	r := runApp(t, []string{"ws", "--keep-going", "--jobs=4", "run", "t"}, inDir(root), withChildPico(), withTerminals(), withEnv("TERM", "xterm-256color"), withEnv("COLUMNS", "100"))
	drawn := ansi.Strip(r.stdout)
	for _, line := range []string{"pico  ws run  4 members · 4 jobs", "✓ packages/lib   acme/lib    done", "✗ apps/api       acme/api    exit 3",
		"── apps/api ──\n\n  pico  run  t\n  › t echo api out; exit 3\napi out\n", "3 succeeded  ·  1 failed  ·  "} {
		if !strings.Contains(drawn, line) {
			t.Errorf("drawn run lacks %q:\n%s", line, drawn)
		}
	}
	// Only the failed member's output shows.
	if r.code != 3 || strings.Contains(drawn, "lib out") {
		t.Errorf("code %d:\n%s", r.code, drawn)
	}
}

// A member's row shows the summary its own run printed.
func TestWorkspaceRowsShowWhatEachMemberDid(t *testing.T) {
	root := t.TempDir()
	repositories := `"repositories": [{"packagist.org": false}, {"type": "path", "url": "../../packages/*"}]`
	for name, content := range map[string]string{
		"pico.config.yaml":           "workspace: [apps/*, packages/*]\n",
		"packages/lib/composer.json": `{"name": "acme/lib", "version": "1.0.0", ` + repositories + `}`,
		"apps/api/composer.json":     `{"name": "acme/api", "version": "1.0.0", "require": {"acme/lib": "^1.0"}, ` + repositories + `}`,
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := runApp(t, []string{"ws", "install"}, inDir(root), withChildPico(), withTerminals(), withEnv("TERM", "xterm-256color"), withEnv("COLUMNS", "100"))
	drawn := ansi.Strip(r.stdout)
	if r.code != 0 || !regexp.MustCompile(`✓ apps/api      acme/api  1 installed  [\d.]+ m?s`).MatchString(drawn) {
		t.Errorf("code %d:\n%s%s", r.code, drawn, r.stderr)
	}
}

// Arguments after -- reach the member's script as given on a terminal too, and rows written to a
// redirected stdout carry no colors.
func TestWorkspaceDrawnRunKeepsTheMemberArguments(t *testing.T) {
	root := scriptTree(t)
	if err := os.WriteFile(filepath.Join(root, "packages/tool/composer.json"),
		[]byte(`{"name": "acme/tool", "version": "1.0.0", "scripts": {"t": "echo args:"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	stdoutPiped := func(e *Env, _ map[string]string) { e.StdoutTerminal = false }
	r := runApp(t, []string{"ws", "-n", "-v", "--filter", "acme/tool", "run", "t", "--", "--x"}, inDir(root), withChildPico(), withTerminals(),
		stdoutPiped, withEnv("TERM", "xterm-256color"), withEnv("COLUMNS", "100"))
	if r.code != 0 || !strings.Contains(r.stdout, "args: --x\n") || strings.Contains(r.stdout, "--ansi") {
		t.Errorf("code %d:\n%s", r.code, r.stdout)
	}
	if !strings.Contains(r.stdout, "✓ packages/tool  acme/tool  done") || strings.Contains(r.stdout, "\x1b") {
		t.Errorf("rows on a redirected stdout:\n%q", r.stdout)
	}
}
