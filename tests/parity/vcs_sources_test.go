package parity

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/testvcs"
)

// vcsTool builds a repository of acme/vcs-lib, whose default branch has a.php and a composer.json,
// and names the version require asks for.
type vcsTool struct {
	name     string
	programs []string
	build    func(t *testing.T, dir string) (url string)
	version  string
	// repoType is the repository type in composer.json. A local svn repository needs "svn": with fossil
	// 2.26 installed, fossil info succeeds in any folder, so Composer's fossil driver claims it first.
	repoType string
	// repository is the composer.json repository entry for url; empty uses repoType.
	repository func(url string) string
	// metadata are the checkout's own folders and files, whose bytes depend on when the tool wrote them.
	metadata []string
}

func runTool(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), args[0], args[1:]...) // #nosec G204 -- VCS commands with test arguments.
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "LC_ALL=C", "USER=t", "HGRCPATH=", "HGPLAIN=1", "HGUSER=t <t@example.com>")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
}

const vcsLibManifest = `{"name": "acme/vcs-lib", "autoload": {"classmap": ["a.php"]}}`

var vcsTools = []vcsTool{
	{name: "svn", repoType: "svn", programs: []string{"svn", "svnadmin"}, version: "dev-trunk", metadata: []string{"/.svn"}, build: func(t *testing.T, dir string) string {
		repo := filepath.Join(dir, "repo")
		runTool(t, dir, "svnadmin", "create", repo)
		url := "file://" + repo
		runTool(t, dir, "svn", "mkdir", "-q", "-m", "layout", url+"/trunk", url+"/branches", url+"/tags")
		wc := filepath.Join(dir, "wc")
		runTool(t, dir, "svn", "checkout", "-q", url+"/trunk", wc)
		writeTestFile(t, filepath.Join(wc, "composer.json"), vcsLibManifest)
		writeTestFile(t, filepath.Join(wc, "a.php"), "<?php class A {}\n")
		runTool(t, wc, "svn", "add", "-q", "composer.json", "a.php")
		runTool(t, wc, "svn", "commit", "-q", "-m", "first")
		return url
	}},
	{name: "hg", repoType: "vcs", programs: []string{"hg"}, version: "dev-default", metadata: []string{"/.hg"}, build: func(t *testing.T, dir string) string {
		repo := filepath.Join(dir, "repo")
		runTool(t, dir, "hg", "init", repo)
		writeTestFile(t, filepath.Join(repo, "composer.json"), vcsLibManifest)
		writeTestFile(t, filepath.Join(repo, "a.php"), "<?php class A {}\n")
		runTool(t, repo, "hg", "commit", "-q", "-A", "-m", "first", "-d", "2024-01-01 00:00 +0000")
		return repo
	}},
	{name: "fossil", repoType: "vcs", programs: []string{"fossil"}, version: "dev-trunk", metadata: []string{"/.fslckout", ".fossil"}, build: func(t *testing.T, dir string) string {
		repo := filepath.Join(dir, "lib.fossil")
		checkout := filepath.Join(dir, "checkout")
		if err := os.MkdirAll(checkout, 0o750); err != nil {
			t.Fatal(err)
		}
		runTool(t, dir, "fossil", "init", repo)
		runTool(t, checkout, "fossil", "open", repo)
		writeTestFile(t, filepath.Join(checkout, "composer.json"), vcsLibManifest)
		writeTestFile(t, filepath.Join(checkout, "a.php"), "<?php class A {}\n")
		runTool(t, checkout, "fossil", "add", "composer.json", "a.php")
		runTool(t, checkout, "fossil", "commit", "-m", "first", "--no-warnings")
		return repo
	}},
	// Composer's Perforce driver reads composer.json through p4 print, whose header line makes it invalid
	// JSON, so no VCS repository yields a package; a package repository reaches the downloader. Its client
	// view of a classic depot keeps the reference's @label and syncs nothing, so this is a stream depot, whose
	// stream spec takes change 1.
	{name: "perforce", programs: []string{"p4", "p4d"}, version: "dev-master", build: func(t *testing.T, dir string) string {
		port, ws, p4 := perforceStream(t, dir)
		writeTestFile(t, filepath.Join(ws, "composer.json"), vcsLibManifest)
		writeTestFile(t, filepath.Join(ws, "a.php"), "<?php class A {}\n")
		p4("", "add", "composer.json", "a.php")
		p4("", "submit", "-d", "first")
		return port
	}, repository: func(port string) string {
		return `{"type": "package", "package": {"name": "acme/vcs-lib", "version": "dev-master", "autoload": {"classmap": ["a.php"]},
			"source": {"type": "perforce", "url": "` + port + `", "reference": "//lib/main@2"}}}`
	}},
}

// perforceStream starts a server with the stream //lib/main and a workspace ws on it, and returns the
// port, the workspace folder and a p4 that runs in it.
func perforceStream(t *testing.T, dir string) (port, ws string, p4 func(stdin string, args ...string) string) {
	t.Helper()
	env := append(os.Environ(), "P4USER=t", "P4CONFIG=", "P4TICKETS="+filepath.Join(dir, "tickets"))
	port = testvcs.StartP4d(t, filepath.Join(dir, "server"), env)
	ws = filepath.Join(dir, "ws")
	if err := os.MkdirAll(ws, 0o750); err != nil {
		t.Fatal(err)
	}
	p4 = func(stdin string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "p4", append([]string{"-p", port, "-c", "ws"}, args...)...) // #nosec G204 -- p4 with test arguments.
		cmd.Dir, cmd.Env, cmd.Stdin = ws, append(env, "PWD="+ws), strings.NewReader(stdin)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("p4 %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	p4("Depot: lib\nType: stream\nStreamDepth: //lib/1\nMap: lib/...\n", "depot", "-i")
	p4(p4("", "stream", "-o", "-t", "mainline", "//lib/main"), "stream", "-i")
	p4("Client: ws\nRoot: "+ws+"\nStream: //lib/main\n", "client", "-i")
	return port, ws, p4
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil { // #nosec G306 -- a test repository.
		t.Fatal(err)
	}
}

// TestVCSSourcesMatchComposer installs a package from each VCS's source with Composer and with Pico, then
// edits it and runs status and reinstall. Exit codes, output and project trees must match, apart from
// the tool's own checkout metadata.
func TestVCSSourcesMatchComposer(t *testing.T) {
	oracle := pinnedOracle(t)
	pico := buildPico(t)
	withUmask022(t)
	for _, tool := range vcsTools {
		t.Run(tool.name, func(t *testing.T) {
			testvcs.Require(t, tool.programs...)
			url := tool.build(t, t.TempDir())
			composerProject, picoProject := t.TempDir(), t.TempDir()
			repository := `{"type": "` + tool.repoType + `", "url": "` + url + `"}`
			if tool.repository != nil {
				repository = tool.repository(url)
			}
			manifest := `{"name": "acme/app", "repositories": [{"packagist.org": false}, ` + repository + `]}`
			for _, project := range []string{composerProject, picoProject} {
				writeTestFile(t, filepath.Join(project, "composer.json"), manifest)
			}
			// Pico writes composer.lock too, so the trees compare.
			writeTestFile(t, filepath.Join(picoProject, "pico.config.yaml"), "composer-lock: true\n")
			composerOracle := oracle
			composerOracle.Home = t.TempDir()
			picoOracle := Oracle{PHP: pico, Home: t.TempDir(), Env: oracle.Env}
			picoOracle.Env = append(picoOracle.Env, "PICO_STORE_DIR="+filepath.Join(picoOracle.Home, "store"))
			// fossil records a user with each checkout; hg and fossil read no user configuration.
			for _, o := range []*Oracle{&composerOracle, &picoOracle} {
				o.Env = append(o.Env, "USER=t", "HGRCPATH=", "HGPLAIN=1", "P4USER=t", "P4CONFIG=")
			}
			edit := func() {
				for _, project := range []string{composerProject, picoProject} {
					file := filepath.Join(project, "vendor", "acme", "vcs-lib", "a.php")
					_ = os.Chmod(file, 0o644) // #nosec G302 -- p4 syncs files read-only.
					writeTestFile(t, file, "<?php class A { /* edited */ }\n")
				}
			}
			steps := []struct {
				args    []string
				env     []string
				before  func()
				compare bool
			}{
				{args: []string{"require", "acme/vcs-lib:" + tool.version, "--prefer-source"}},
				{args: []string{"status"}, before: edit, compare: true},
				{args: []string{"status", "-v"}, compare: true},
				{args: []string{"reinstall", "acme/vcs-lib"}},
				{args: []string{"reinstall", "acme/vcs-lib"}, env: []string{"COMPOSER_DISCARD_CHANGES=true"}},
				{args: []string{"status"}, compare: true},
			}
			for _, step := range steps {
				if step.before != nil {
					step.before()
				}
				c, p := composerOracle, picoOracle
				c.Env, p.Env = append(c.Env, step.env...), append(p.Env, step.env...)
				want := mustRun(t, c, composerProject, step.args)
				got, err := p.runBinary(context.Background(), picoProject, step.args...)
				if err != nil {
					t.Fatal(err)
				}
				name := strings.Join(step.args, " ")
				if got.ExitCode != want.ExitCode {
					t.Errorf("%s: exit code %d, Composer %d\n pico:\n%s\n composer:\n%s", name, got.ExitCode, want.ExitCode, got.Stderr, want.Stderr)
				}
				if step.compare {
					compareOutput(t, "stdout", got.Stdout, picoProject, want.Stdout, composerProject)
					compareOutput(t, "stderr", got.Stderr, picoProject, want.Stderr, composerProject)
				}
				compareTrees(t, withoutMetadata(snapshotTree(t, picoProject), tool.metadata), withoutMetadata(snapshotTree(t, composerProject), tool.metadata))
				if t.Failed() {
					t.Fatalf("after %s\n pico:\n%s%s\n composer:\n%s%s", name, got.Stdout, got.Stderr, want.Stdout, want.Stderr)
				}
			}
		})
	}
}

// With only pico.lock, an install rebuilds each source package's lock entry from its own composer.json,
// which Pico reads at the locked reference before the package is installed.
func TestPicoLockInstallsSourcePackages(t *testing.T) {
	pico := buildPico(t)
	for _, tool := range vcsTools {
		t.Run(tool.name, func(t *testing.T) {
			testvcs.Require(t, tool.programs...)
			url := tool.build(t, t.TempDir())
			repository := `{"type": "` + tool.repoType + `", "url": "` + url + `"}`
			if tool.repository != nil {
				repository = tool.repository(url)
			}
			project := t.TempDir()
			writeTestFile(t, filepath.Join(project, "composer.json"), `{"name": "acme/app", "repositories": [{"packagist.org": false}, `+repository+`]}`)
			o := Oracle{PHP: pico, Home: t.TempDir()}
			o.Env = []string{"PICO_STORE_DIR=" + filepath.Join(o.Home, "store"), "USER=t", "HGRCPATH=", "HGPLAIN=1", "P4USER=t", "P4CONFIG="}
			for _, args := range [][]string{{"require", "acme/vcs-lib:" + tool.version, "--prefer-source"}, {"install"}} {
				if args[0] == "install" {
					_ = os.Remove(filepath.Join(project, "composer.lock"))
					if err := os.RemoveAll(filepath.Join(project, "vendor")); err != nil {
						t.Fatal(err)
					}
				}
				got, err := o.runBinary(t.Context(), project, args...)
				if err != nil || got.ExitCode != 0 {
					t.Fatalf("%v: exit %d, %v\n%s%s", args, got.ExitCode, err, got.Stdout, got.Stderr)
				}
			}
			if _, err := os.Stat(filepath.Join(project, "vendor", "acme", "vcs-lib", "a.php")); err != nil {
				t.Errorf("acme/vcs-lib is not installed: %v", err)
			}
		})
	}
}

// withoutMetadata leaves out the paths ending in one of metadata, and what is inside them.
func withoutMetadata(tree map[string]string, metadata []string) map[string]string {
	for path := range tree {
		for _, suffix := range metadata {
			if strings.HasSuffix(path, suffix) || strings.Contains(path, suffix+"/") {
				delete(tree, path)
			}
		}
	}
	return tree
}

// A Perforce source with a symlink and files below it is refused before p4 syncs anything, since the files
// would be written wherever the link points to, and the client is removed (5580a837d). On a case-sensitive
// server, Link and link/x.php both exist at head; Composer compares them case-insensitively.
func TestPerforceRefusesFilesBelowASymlink(t *testing.T) {
	testvcs.Require(t, "p4", "p4d")
	oracle := pinnedOracle(t)
	pico := buildPico(t)
	dir := t.TempDir()
	port, ws, p4 := perforceStream(t, dir)
	outside := filepath.Join(dir, "outside")
	if err := os.MkdirAll(filepath.Join(ws, "link"), 0o750); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(ws, "composer.json"), vcsLibManifest)
	writeTestFile(t, filepath.Join(ws, "a.php"), "<?php class A {}\n")
	writeTestFile(t, filepath.Join(ws, "link", "x.php"), "<?php // below the link\n")
	p4("", "add", "composer.json", "a.php", "link/x.php")
	p4("", "submit", "-d", "files")
	// The local link folder goes first, since a case-insensitive file system holds only one of link and Link.
	if err := os.RemoveAll(filepath.Join(ws, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(ws, "Link")); err != nil {
		t.Fatal(err)
	}
	p4("", "add", "-t", "symlink", "Link")
	p4("", "submit", "-d", "link")
	manifest := `{"name": "acme/app", "repositories": [{"packagist.org": false}, {"type": "package", "package": {"name": "acme/vcs-lib",
		"version": "dev-master", "source": {"type": "perforce", "url": "` + port + `", "reference": "//lib/main@3"}}}]}`
	composerProject, picoProject := t.TempDir(), t.TempDir()
	for _, project := range []string{composerProject, picoProject} {
		writeTestFile(t, filepath.Join(project, "composer.json"), manifest)
	}
	composerOracle := oracle
	composerOracle.Home = t.TempDir()
	picoOracle := Oracle{PHP: pico, Home: t.TempDir(), Env: oracle.Env}
	for _, o := range []*Oracle{&composerOracle, &picoOracle} {
		o.Env = append(o.Env, "USER=t", "P4USER=t", "P4CONFIG=", "P4TICKETS="+filepath.Join(o.Home, "tickets"))
	}
	args := []string{"require", "acme/vcs-lib:dev-master", "--prefer-source"}
	want := mustRun(t, composerOracle, composerProject, args)
	got, err := picoOracle.runBinary(context.Background(), picoProject, args...)
	if err != nil {
		t.Fatal(err)
	}
	// Both tools wrap the message, Composer even inside words, and the temporary paths decide where.
	contains := func(s, text string) bool {
		return strings.Contains(strings.Join(strings.Fields(s), ""), strings.Join(strings.Fields(text), ""))
	}
	if want.ExitCode == 0 || !contains(want.Stderr, "which is not supported.") {
		t.Fatalf("Composer exited %d without refusing the source:\n%s", want.ExitCode, want.Stderr)
	}
	// Pico draws its own error box and syncs into a staging folder, so only the refusal itself compares.
	refusal := "The Perforce source //lib/main@3 contains the symbolic link"
	if got.ExitCode != want.ExitCode || !contains(got.Stderr, refusal) || !contains(got.Stderr, "which is not supported.") {
		t.Errorf("pico exited %d, Composer %d:\n%s", got.ExitCode, want.ExitCode, got.Stderr)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("files were written through the link: %v", entries)
	}
	if clients := p4("", "clients"); strings.Contains(clients, "composer_perforce_") {
		t.Errorf("a client was left behind:\n%s", clients)
	}
}
