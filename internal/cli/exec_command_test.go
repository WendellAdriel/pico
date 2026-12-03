package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// execProject is a project with one bin entry and two binaries in its bin-dir: hello and tool print their
// arguments and the directory they run in, and fail exits with 3.
func execProject(t *testing.T, dir string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, "composer.json"), []byte(`{"name": "acme/app", "version": "1.0.0", "bin": ["bin/hello"]}`))
	writeFile(t, filepath.Join(dir, "bin", "hello"), []byte("#!/bin/sh\necho \"hello $* in $(pwd -P)\"\n"))
	writeFile(t, filepath.Join(dir, "vendor", "bin", "tool"), []byte("#!/bin/sh\necho \"tool $* in $(pwd -P)\"\n"))
	writeFile(t, filepath.Join(dir, "vendor", "bin", "fail"), []byte("#!/bin/sh\necho failing\nexit 3\n"))
	for _, bin := range []string{"bin/hello", "vendor/bin/tool", "vendor/bin/fail"} {
		if err := os.Chmod(filepath.Join(dir, bin), 0o755); err != nil { // #nosec G302 -- test binaries.
			t.Fatal(err)
		}
	}
}

// Under global, exec finds the binary in the global project but runs it where the user ran Pico.
func TestExecUnderGlobalRunsInTheStartingDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test binaries are shell scripts")
	}
	start, _ := filepath.EvalSymlinks(t.TempDir())
	t.Chdir(start)
	home := filepath.Join(t.TempDir(), "composer")
	execProject(t, home)
	r := runApp(t, []string{"global", "exec", "tool", "--", "a", "b c"}, withEnv("COMPOSER_HOME", home), withRealChdir())
	if r.code != 0 || r.stdout != "tool a b c in "+start+"\n" {
		t.Fatalf("code %d, stdout %q, stderr:\n%s", r.code, r.stdout, r.stderr)
	}
}

// On a color terminal --list draws the binaries with where each comes from, and a failing binary's exit
// code is exec's without a card of Pico's.
func TestExecDrawsTheListAndPassesTheExitCode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test binaries are shell scripts")
	}
	dir := t.TempDir()
	execProject(t, dir)
	t.Chdir(dir)
	drawn := []runOption{inDir(dir), withTerminals(), withOneStream(), withEnv("TERM", "xterm-256color"), withEnv("COLUMNS", "100")}
	r := runApp(t, []string{"exec", "--list"}, drawn...)
	got := ansi.Strip(r.stdout)
	for _, want := range []string{"pico  exec  composer.json · --list", "│ fail   vendor/bin  │", "│ hello  project bin │", "3 binaries  ·  1 project bin, 2 from vendor/bin"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
	r = runApp(t, []string{"exec", "fail"}, drawn...)
	if got := ansi.Strip(r.stdout); r.code != 3 || strings.TrimSpace(got) != "failing" {
		t.Errorf("code %d, output:\n%s", r.code, got)
	}
}
