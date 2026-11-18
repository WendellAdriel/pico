package patches

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

const readme = "# Acme Lib\n\nA small library.\nLine four.\n"

// lines collects what the plan writes, one message per line.
type lines []string

func (l *lines) WriteAt(v ui.Verbosity, message string) {
	if v <= ui.Normal {
		*l = append(*l, message)
	}
}

// project copies the test patches into a new project and returns its directory.
func project(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "patches"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"lib.patch", "two.patch"} {
		data, err := os.ReadFile(filepath.Join("testdata", "patches", name))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, "patches", name), string(data))
	}
	return dir
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil { // #nosec G703 -- a test fixture.
		t.Fatal(err)
	}
}

func decode(t *testing.T, s string) *phpjson.Array {
	t.Helper()
	v, err := phpjson.DecodeString(s, true)
	if err != nil {
		t.Fatal(err)
	}
	return v.(*phpjson.Array)
}

func options(t *testing.T, dir, extra, lockedPackages string, out Output) Options {
	t.Helper()
	return Options{
		Ctx:    context.Background(),
		Out:    out,
		Getenv: func(string) (string, bool) { return "", false },
		Sources: Sources{Extra: decode(t, extra), Dir: dir, LockData: func() (*phpjson.Array, error) {
			if lockedPackages == "" {
				return nil, nil
			}
			return decode(t, `{"packages": `+lockedPackages+`}`), nil
		}},
		ComposerFile: filepath.Join(dir, "composer.json"),
		CacheDir:     t.TempDir(),
		Git:          gitutil.New(context.Background(), os.Environ()),
	}
}

// The lock and messages match what composer-patches 2.0.0 wrote for the same definitions (testdata/*.lock.json).
func TestPrepareWritesThePluginsLock(t *testing.T) {
	const created = "<warning>patches.lock.json does not exist. Creating a new patches.lock.json.</warning>"
	const root = "  - <info>Resolving patches from root package.</info>"
	const deps = "  - <info>Resolving patches from dependencies.</info>"
	for _, c := range []struct {
		name, extra, locked, patchesFile string
		output                           []string
	}{
		{"root", `{"patches": {"acme/lib": {"Retitle the README": "patches/lib.patch"}}}`, `[]`, "", []string{created, root, deps}},
		{"mixed", `{"patches": {"acme/lib": [{"description": "Retitle", "url": "patches/lib.patch", "depth": 1, "extra": {"note": "x"}}, {"description": "Dup", "url": "patches/lib.patch"}]}, "composer-patches": {"patches-file": "more.json"}}`, `[]`,
			`{"patches": {"acme/lib": {"Other": "patches/two.patch"}}}`, []string{created, root, "  - <info>Resolving patches from patches file.</info>", deps}},
		{"empty", `{}`, `[]`, "", []string{created, deps}},
		{"dependency", `{"patches": {"acme/lib": {"Root one": "patches/two.patch"}}}`,
			`[{"name": "acme/lib", "extra": {"patches": {"acme/lib": [{"description": "From the lib", "url": "patches/lib.patch", "sha256": "59f7729d19f73b3fc6faf7834987807abcdf060c6c66bef33f8e15701dae7e2b"}]}}}]`, "", []string{created, root, deps}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := project(t)
			if c.patchesFile != "" {
				writeFile(t, filepath.Join(dir, "more.json"), c.patchesFile)
			}
			var out lines
			if _, err := Prepare(options(t, dir, c.extra, c.locked, &out)); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(dir, "patches.lock.json"))
			if err != nil {
				t.Fatal(err)
			}
			want, err := os.ReadFile(filepath.Join("testdata", c.name+".lock.json"))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(want) {
				t.Errorf("patches.lock.json:\n%s\nwant:\n%s", got, want)
			}
			if strings.Join(out, "\n") != strings.Join(c.output, "\n") {
				t.Errorf("output:\n%s\nwant:\n%s", strings.Join(out, "\n"), strings.Join(c.output, "\n"))
			}
		})
	}
}

// Without a composer.lock, dependencies' patches are not read, and the plugin says so.
func TestPrepareWithoutComposerLock(t *testing.T) {
	var out lines
	if _, err := Prepare(options(t, project(t), `{}`, "", &out)); err != nil {
		t.Fatal(err)
	}
	want := "  - <info>Composer lock file does not exist.</info>\n  - <info>Patches defined in dependencies will not be resolved.</info>"
	if got := strings.Join(out[1:], "\n"); got != want {
		t.Errorf("output:\n%s", got)
	}
}

// A lock that still matches is left alone, quietly; an edited patch file rewrites it and changes the digest.
func TestPrepareFollowsPatchFiles(t *testing.T) {
	dir := project(t)
	extra := `{"patches": {"acme/lib": {"Retitle the README": "patches/lib.patch"}}}`
	first, err := Prepare(options(t, dir, extra, `[]`, &lines{}))
	if err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(dir, "patches.lock.json")
	written, _ := os.ReadFile(lockPath)

	var out lines
	again, err := Prepare(options(t, dir, extra, `[]`, &out))
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 0 || again.Digest("acme/lib") != first.Digest("acme/lib") {
		t.Errorf("an unchanged project wrote %q, digest %s then %s", out, first.Digest("acme/lib"), again.Digest("acme/lib"))
	}

	writeFile(t, filepath.Join(dir, "patches", "lib.patch"), strings.Replace(readFileString(t, filepath.Join(dir, "patches", "lib.patch")), "(patched)", "(edited)", 1))
	out = nil
	edited, err := Prepare(options(t, dir, extra, `[]`, &out))
	if err != nil {
		t.Fatal(err)
	}
	if rewritten, _ := os.ReadFile(lockPath); string(rewritten) == string(written) {
		t.Error("patches.lock.json kept the old checksum")
	}
	if edited.Digest("acme/lib") == first.Digest("acme/lib") || len(out) == 0 || !strings.Contains(out[0], "Updating it") {
		t.Errorf("an edited patch gave output %q", out)
	}
	if edited.Digest("cweagans/composer-patches") != "" || edited.Digest("acme/other") != "" {
		t.Error("unpatched packages have a digest")
	}
}

func readFileString(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// Patches apply inside a project that is itself a git repository, leaving no repository behind; one that
// does not apply names itself and the package.
func TestApply(t *testing.T) {
	dir := project(t)
	if out, err := exec.CommandContext(context.Background(), "git", "-C", dir, "init").CombinedOutput(); err != nil { // #nosec G204 -- git init in a test folder.
		t.Fatalf("git init: %v\n%s", err, out)
	}
	pkg := filepath.Join(dir, "vendor", "acme", "lib")
	if err := os.MkdirAll(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(pkg, "README.md"), readme)
	plan, err := Prepare(options(t, dir, `{"patches": {"acme/lib": {"Retitle": "patches/lib.patch", "Line four": "patches/two.patch"}}}`, `[]`, &lines{}))
	if err != nil {
		t.Fatal(err)
	}
	var out lines
	plan.out = &out
	if err := plan.Apply("acme/lib", pkg); err != nil {
		t.Fatal(err)
	}
	if got := readFileString(t, filepath.Join(pkg, "README.md")); got != "# Acme Lib (patched)\n\nA small library.\nLine four, patched.\n" {
		t.Errorf("README.md:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(pkg, ".git")); !os.IsNotExist(err) {
		t.Errorf("the temporary repository is left: %v", err)
	}
	if strings.Join(out, "\n") != "  - Patching <info>acme/lib</info>" {
		t.Errorf("output %q", out)
	}

	err = plan.Apply("acme/lib", pkg)
	if err == nil || err.Error() != "No available patcher was able to apply patch patches/lib.patch to acme/lib" {
		t.Errorf("applying twice: %v", err)
	}
}

// A remote patch is downloaded once into the patches cache and checked against its checksum.
func TestRemotePatch(t *testing.T) {
	body := readFileString(t, filepath.Join("testdata", "patches", "lib.patch"))
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	dir := project(t)
	o := options(t, dir, `{"patches": {"acme/lib": {"Remote": "`+server.URL+`/lib.patch"}}}`, `[]`, &lines{})
	o.HTTP = httpClient(t)
	plan, err := Prepare(o)
	if err != nil {
		t.Fatal(err)
	}
	if plan.patches.For("acme/lib")[0].SHA256 != "59f7729d19f73b3fc6faf7834987807abcdf060c6c66bef33f8e15701dae7e2b" {
		t.Errorf("checksum %s", plan.patches.For("acme/lib")[0].SHA256)
	}
	pkg := filepath.Join(dir, "lib")
	if err := os.MkdirAll(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(pkg, "README.md"), readme)
	if err := plan.Apply("acme/lib", pkg); err != nil {
		t.Fatal(err)
	}
	if _, err := Prepare(o); err != nil {
		t.Fatal(err)
	}
	if requests != 1 {
		t.Errorf("%d requests, want 1", requests)
	}

	bad := options(t, project(t), `{"patches": {"acme/lib": [{"description": "Remote", "url": "`+server.URL+`/lib.patch", "sha256": "abc"}]}}`, `[]`, &lines{})
	bad.HTTP = o.HTTP
	if _, err := Prepare(bad); err == nil || !strings.Contains(err.Error(), "Hash mismatch for patch downloaded from "+server.URL+"/lib.patch") {
		t.Errorf("a wrong checksum gave %v", err)
	}
}

func httpClient(t *testing.T) *transport.Downloader {
	t.Helper()
	cfg := composerconfig.New(func(string) (string, bool) { return "", false }, false, t.TempDir())
	if err := cfg.Merge(decode(t, `{"config": {"secure-http": false}}`), "test"); err != nil {
		t.Fatal(err)
	}
	terminalIO := &ui.IO{Out: io.Discard, Err: io.Discard}
	terminal := transport.TerminalIO{IO: terminalIO}
	settings, err := transport.SettingsFrom(cfg, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	client, err := transport.New(settings, transport.NewAuth(cfg, terminal, nil), terminal, transport.NewProxies(func(string) string { return "" }))
	if err != nil {
		t.Fatal(err)
	}
	return client
}
