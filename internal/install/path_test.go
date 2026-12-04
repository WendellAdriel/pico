package install

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
	"github.com/WendellAdriel/pico/internal/ui"
)

type pathCase struct {
	Name    string         `json:"name"`
	URL     string         `json:"url"`
	Path    string         `json:"path"`
	Options map[string]any `json:"options"`
	Mirror  bool           `json:"mirror"`
}

var pathCases = []pathCase{
	{Name: "acme/relative", URL: "../packages/lib", Path: "vendor/acme/relative"},
	{Name: "acme/absolute", URL: "../packages/lib", Path: "vendor/acme/absolute", Options: map[string]any{"relative": false}},
	{Name: "acme/copied", URL: "../packages/lib/", Path: "vendor/acme/copied", Options: map[string]any{"symlink": false}},
	{Name: "acme/env", URL: "../packages/lib", Path: "vendor/acme/env", Mirror: true},
	{Name: "acme/forced", URL: "../packages/lib", Path: "vendor/acme/forced", Options: map[string]any{"symlink": true}, Mirror: true},
	{Name: "acme/present", URL: "../packages/lib", Path: "../packages/lib/"},
	{Name: "acme/inside", URL: "../packages/lib", Path: "../packages/lib/sub/deep"},
	{Name: "acme/missing", URL: "../packages/nope", Path: "vendor/acme/missing"},
	{Name: "acme/file", URL: "../packages/lib/README.md", Path: "vendor/acme/file"},
}

// pathFixture lays out a path repository and an empty project, returning the project directory.
func pathFixture(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	lib := filepath.Join(root, "packages", "lib")
	files := map[string]string{
		".gitattributes": "/tests export-ignore\n*.dist export-ignore\n", "README.md": "readme", "src/A.php": "<?php\n",
		"tests/T.php": "<?php\n", "phpunit.xml.dist": "<x/>", "bin/tool": "#!/bin/sh\n", "sub/deep/x": "x", ".git/HEAD": "ref",
	}
	for name, content := range files {
		path := filepath.Join(lib, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(lib, "bin", "tool"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(lib, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("src/A.php", filepath.Join(lib, "alias.php")); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(filepath.Join(project, "vendor"), 0o755); err != nil {
		t.Fatal(err)
	}
	return project
}

// tree lists a path: a link's target, or every entry below a directory with its mode and content.
func tree(t *testing.T, path string) map[string]string {
	t.Helper()
	entries := map[string]string{}
	info, err := os.Lstat(path)
	if err != nil {
		return entries
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		target, _ := os.Readlink(path)
		entries["."] = "link " + target
		return entries
	}
	err = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == path {
			return err
		}
		rel, _ := filepath.Rel(path, p)
		info, err := os.Lstat(p)
		switch {
		case err != nil:
			return err
		case info.Mode()&fs.ModeSymlink != 0:
			target, _ := os.Readlink(p)
			entries[rel] = "link " + target
		case d.IsDir():
			entries[rel] = "dir"
		default:
			data, err := os.ReadFile(p) // #nosec G122 -- a test tree.
			if err != nil {
				return err
			}
			entries[rel] = fmt.Sprintf("%o %s", info.Mode().Perm(), data)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func pathPackage(t *testing.T, c pathCase) packages.Interface {
	t.Helper()
	config := phpjson.NewArray()
	config.SetString("name", c.Name)
	config.SetString("version", "1.0.0")
	dist := phpjson.NewArray()
	dist.SetString("type", "path")
	dist.SetString("url", c.URL)
	dist.SetString("reference", "abc")
	config.SetString("dist", dist)
	if c.Options != nil {
		options := phpjson.NewArray()
		for _, key := range []string{"relative", "symlink"} {
			if value, ok := c.Options[key]; ok {
				options.SetString(key, value)
			}
		}
		config.SetString("transport-options", options)
	}
	pkg, err := packages.Loader{LoadOptions: true}.Load(config, packages.KindComplete)
	if err != nil {
		t.Fatal(err)
	}
	return pkg
}

type pathResult struct {
	Output string            `json:"output"`
	Error  string            `json:"error"`
	Tree   map[string]string `json:"tree"`
}

// Installing a path package must link or mirror it as Composer's PathDownloader does, with the same output
// and errors, even though Pico writes to a staging path and renames it into place.
func TestPathInstallMatchesComposer(t *testing.T) {
	composerProject, picoProject := pathFixture(t), pathFixture(t)
	var want map[string]pathResult
	testphp.Composer(t, `
		chdir($input['cwd']);
		$out = [];
		foreach ($input['cases'] as $case) {
			$io = new Composer\IO\BufferIO('', Symfony\Component\Console\Output\OutputInterface::VERBOSITY_NORMAL);
			$config = new Composer\Config(false, $input['cwd']);
			$downloader = new Composer\Downloader\PathDownloader($io, $config, new Composer\Util\HttpDownloader($io, $config));
			$package = new Composer\Package\CompletePackage($case['name'], '1.0.0.0', '1.0.0');
			$package->setDistType('path');
			$package->setDistUrl($case['url']);
			$package->setDistReference('abc');
			$package->setTransportOptions($case['options'] ?? []);
			if ($case['mirror']) { putenv('COMPOSER_MIRROR_PATH_REPOS=1'); }
			$error = '';
			try {
				$downloader->download($package, $case['path']);
				$downloader->install($package, $case['path']);
			} catch (\Exception $e) {
				$error = $e->getMessage();
			}
			putenv('COMPOSER_MIRROR_PATH_REPOS');
			$tree = [];
			$path = rtrim($case['path'], '/');
			if (is_link($path)) {
				$tree['.'] = 'link '.readlink($path);
			} elseif (is_dir($path) && strpos($case['name'], 'present') === false) {
				$it = new RecursiveIteratorIterator(new RecursiveDirectoryIterator($path, FilesystemIterator::SKIP_DOTS), RecursiveIteratorIterator::SELF_FIRST);
				foreach ($it as $file) {
					$p = $file->getPathname();
					$rel = substr($p, strlen($path) + 1);
					$tree[$rel] = is_link($p) ? 'link '.readlink($p) : (is_dir($p) ? 'dir' : sprintf('%o %s', fileperms($p) & 0777, file_get_contents($p)));
				}
			}
			$out[$case['name']] = ['output' => $io->getOutput(), 'error' => $error, 'tree' => (object) $tree];
		}
		echo json_encode($out);
	`, map[string]any{"cwd": composerProject, "cases": pathCases}, &want)
	if len(want) != len(pathCases) {
		t.Fatalf("Composer returned %d cases", len(want))
	}

	t.Chdir(picoProject)
	for _, c := range pathCases {
		var errOut bytes.Buffer
		env := map[string]string{}
		if c.Mirror {
			env["COMPOSER_MIRROR_PATH_REPOS"] = "1"
		}
		d := &pathDownloader{io: &ui.IO{Err: &errOut, Verbosity: ui.Normal}, cwd: picoProject, getenv: func(name string) (string, bool) {
			value, ok := env[name]
			return value, ok
		}}
		pkg := pathPackage(t, c)
		gotErr := ""
		stage := filepath.Join(filepath.Dir(trimTrailingSlash(c.Path)), ".stage")
		err := d.check(pkg, c.Path)
		if err == nil {
			err = d.install(pkg, c.Path, stage, true)
		}
		if err == nil && !d.present(pkg, c.Path) {
			err = os.Rename(stage, trimTrailingSlash(c.Path))
		}
		if err != nil {
			gotErr = err.Error()
		}
		w := want[c.Name]
		w.Error = strings.ReplaceAll(w.Error, filepath.Dir(composerProject), filepath.Dir(picoProject))
		for key, value := range w.Tree {
			w.Tree[key] = strings.ReplaceAll(value, filepath.Dir(composerProject), filepath.Dir(picoProject))
		}
		if gotErr != w.Error {
			t.Errorf("%s: error %q, want %q", c.Name, gotErr, w.Error)
		}
		if got := errOut.String(); got != ui.Format(w.Output, false) {
			t.Errorf("%s: output %q, want %q", c.Name, got, w.Output)
		}
		got := map[string]string{}
		if c.Name != "acme/present" {
			got = tree(t, trimTrailingSlash(c.Path))
		}
		compareTrees(t, c.Name, got, w.Tree)
	}
	if len(want["acme/copied"].Tree) < 5 || want["acme/relative"].Tree["."] == "" {
		t.Fatalf("Composer trees look wrong: %v", want)
	}
}

func compareTrees(t *testing.T, name string, got, want map[string]string) {
	t.Helper()
	var keys []string
	for key := range want {
		keys = append(keys, key)
	}
	for key := range got {
		if _, ok := want[key]; !ok {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		if got[key] != want[key] {
			t.Errorf("%s: %s is %q, want %q", name, key, got[key], want[key])
		}
	}
}

// Removing a linked path package deletes the link only, and a source installed in place stays.
func TestPathRemoveKeepsTheSource(t *testing.T) {
	project := pathFixture(t)
	t.Chdir(project)
	var errOut bytes.Buffer
	d := &pathDownloader{io: &ui.IO{Err: &errOut, Verbosity: ui.Normal}, cwd: project, getenv: func(string) (string, bool) { return "", false }}
	linked := pathPackage(t, pathCases[0])
	if err := d.install(linked, "vendor/acme/relative", "vendor/acme/relative", false); err != nil {
		t.Fatal(err)
	}
	if err := d.remove(linked, "vendor/acme/relative", true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat("vendor/acme/relative"); !os.IsNotExist(err) {
		t.Fatalf("link still there: %v", err)
	}
	if _, err := os.Stat("../packages/lib/src/A.php"); err != nil {
		t.Fatalf("source damaged: %v", err)
	}
	present := pathPackage(t, pathCases[5])
	if err := d.remove(present, "../packages/lib", true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("../packages/lib/src/A.php"); err != nil {
		t.Fatalf("source removed: %v", err)
	}
	want := "  - Removing acme/relative (1.0.0)\n  - Removing acme/present (1.0.0), source is still present in ../packages/lib\n"
	if errOut.String() != want {
		t.Fatalf("output %q, want %q", errOut.String(), want)
	}
}

// eventsView keeps what a drawn command's view receives.
type eventsView struct {
	events   []ui.Event
	messages []string
}

func (v *eventsView) Event(e ui.Event)                    { v.events = append(v.events, e) }
func (v *eventsView) Message(_ ui.Verbosity, text string) { v.messages = append(v.messages, text) }
func (v *eventsView) Notice(_ ui.Verbosity, n ui.Notice)  {}
func (v *eventsView) Close(bool)                          {}

// A drawn command shows path packages as rows in its panel, with Composer's line kept as the event's text.
func TestPathOperationsReachTheView(t *testing.T) {
	project := pathFixture(t)
	t.Chdir(project)
	view := &eventsView{}
	d := &pathDownloader{io: &ui.IO{Err: &bytes.Buffer{}, Verbosity: ui.Normal, View: view}, cwd: project, getenv: func(string) (string, bool) { return "", false }}
	pkg := pathPackage(t, pathCases[0])
	if err := d.install(pkg, "vendor/acme/relative", "vendor/acme/relative", true); err != nil {
		t.Fatal(err)
	}
	if err := d.remove(pkg, "vendor/acme/relative", true); err != nil {
		t.Fatal(err)
	}
	if len(view.messages) != 0 {
		t.Fatalf("plain lines reached the view: %q", view.messages)
	}
	want := []ui.PackageRow{
		{Action: ui.ActionInstall, Name: "acme/relative", To: "1.0.0", Note: "Symlinking from ../packages/lib"},
		{Action: ui.ActionRemove, Name: "acme/relative", To: "1.0.0"},
	}
	if len(view.events) != len(want) {
		t.Fatalf("events %+v, want rows %+v", view.events, want)
	}
	for i, event := range view.events {
		if event.Kind != ui.EventPackageOperation || event.Row != want[i] {
			t.Errorf("event %d is %+v, want a package operation with row %+v", i, event, want[i])
		}
	}
}
