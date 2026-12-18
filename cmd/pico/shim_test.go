package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpinstall"
)

// Started as php, Pico runs the chosen build with every argument, stdin and the exit code. Without a
// PHP to run it shows what to install and exits 127, and it never runs itself through PATH.
func TestPHPShim(t *testing.T) {
	root := t.TempDir()
	home, shim, project := filepath.Join(root, "home"), filepath.Join(root, "shim"), filepath.Join(root, "app")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	// other holds a second link to Pico named php, which the shim must not run.
	other := filepath.Join(root, "other")
	for _, dir := range []string{shim, other} {
		if err := phpinstall.LinkShim(dir, picoBinary); err != nil {
			t.Fatal(err)
		}
	}
	m, err := phpinstall.Local(func(key string) (string, bool) { return home, key == "HOME" })
	if err != nil {
		t.Fatal(err)
	}
	// The fake build prints its arguments and stdin, then exits with the code its last argument names.
	build := filepath.Join(m.Dir, "common", "8.3.13", "php")
	writeGateFile(t, build, "#!/bin/sh\necho \"8.3.13 $PHPRC $*\"\n/bin/cat\neval \"exit \\${$#}\"\n")
	if err := os.Chmod(build, 0o755); err != nil {
		t.Fatal(err)
	}
	php := func(stdin string, args ...string) (int, string, string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), filepath.Join(shim, "php"), args...) // #nosec G204 -- the shim built for this test.
		cmd.Dir, cmd.Stdin = project, strings.NewReader(stdin)
		cmd.Env = []string{"HOME=" + home, "PATH=" + shim + ":" + other, "PICO_SHIM_DIR=" + shim, "NO_COLOR=1"}
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			t.Fatal(err)
		}
		return cmd.ProcessState.ExitCode(), stdout.String(), stderr.String()
	}

	code, _, stderr := php("", "-v")
	if code != 127 || !strings.Contains(stderr, "no PHP to run") {
		t.Errorf("no choice, only links to Pico on PATH: exit %d\n%s", code, stderr)
	}
	writeGateFile(t, filepath.Join(project, "pico.config.yaml"), "php: \"8.2\"\n")
	code, _, stderr = php("", "-v")
	if code != 127 || !strings.Contains(stderr, `Run "pico php install 8.2"`) {
		t.Errorf("missing build: exit %d\n%s", code, stderr)
	}
	writeGateFile(t, filepath.Join(project, "pico.config.yaml"), "php: \"8.3\"\n")
	code, stdout, stderr := php("from stdin", "-r", "exit 3;", "3")
	if want := "8.3.13 " + m.IniFile() + " -r exit 3; 3\nfrom stdin"; code != 3 || stdout != want {
		t.Errorf("pinned build: exit %d, stdout %q, want exit 3 and %q\n%s", code, stdout, want, stderr)
	}
}
