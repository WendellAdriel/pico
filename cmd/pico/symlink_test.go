package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/testvcs"
)

// A project reached through a symlink, such as /tmp on macOS, gets the autoload files Composer writes there:
// paths relative to $vendorDir, as PHP's getcwd() resolves the symlink that the shell's $PWD keeps.
// Scripts still see the shell's $PWD, as under Composer.
func TestSymlinkedWorkingDirectoryKeepsAutoloadPathsRelative(t *testing.T) {
	testvcs.Require(t, "php")
	root := t.TempDir()
	real := filepath.Join(root, "real")
	writeGateFile(t, filepath.Join(real, "lib", "composer.json"), `{"name": "acme/lib", "version": "1.0.0", "autoload": {"psr-4": {"Acme\\Lib\\": "src/"}}}`)
	writeGateFile(t, filepath.Join(real, "lib", "src", "Thing.php"), "<?php\nnamespace Acme\\Lib;\nclass Thing {}\n")
	writeGateFile(t, filepath.Join(real, "app", "composer.json"), `{
    "repositories": [{"packagist.org": false}, {"type": "path", "url": "../lib", "options": {"symlink": false}}],
    "require": {"acme/lib": "1.0.0"},
    "scripts": {"post-autoload-dump": "echo \"pwd=$PWD\" > pwd.txt"}
}`)
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(link, "app")
	m := machine(filepath.Join(root, "machine"))
	for _, args := range [][]string{{"install"}, {"dump-autoload"}} {
		cmd := exec.CommandContext(t.Context(), picoBinary, append(args, "--no-ansi")...) // #nosec G204 -- the binary built for this test.
		cmd.Dir, cmd.Env = app, append(m.env(), "PWD="+app)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", args[0], err, out)
		}
	}
	psr4, err := os.ReadFile(filepath.Join(real, "app", "vendor", "composer", "autoload_psr4.php")) // #nosec G304 -- the test's project.
	if err != nil {
		t.Fatal(err)
	}
	if want := `'Acme\\Lib\\' => array($vendorDir . '/acme/lib/src'),`; !strings.Contains(string(psr4), want) {
		t.Errorf("autoload_psr4.php lacks %s:\n%s", want, psr4)
	}
	if pwd, err := os.ReadFile(filepath.Join(real, "app", "pwd.txt")); err != nil || string(pwd) != "pwd="+app+"\n" { // #nosec G304 -- the test's project.
		t.Errorf("the script saw %q (%v), want pwd=%s", pwd, err, app)
	}
}
