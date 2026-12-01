package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompleteListsPicoCommandsAndNamesTheScriptAfterPico(t *testing.T) {
	dir := t.TempDir()
	r := runApp(t, []string{"_complete", "-n", "-sbash", "-c1", "-ipico"}, inDir(dir))
	if r.code != 0 || !strings.Contains(r.stdout, "\nrequire\nr\nadd\n") || !strings.Contains(r.stdout, "\npatch\npatch-commit\n") {
		t.Fatalf("_complete: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	r = runApp(t, []string{"completion", "bash"}, inDir(dir))
	if r.code != 0 || !strings.Contains(r.stdout, "\ncomplete -F _sf_pico pico\n") {
		t.Fatalf("completion: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestCompleteGlobalCompletesTheCommandInComposerHome(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(home, "composer.json"), []byte(`{"require": {"acme/tool": "^1.0"}, "require-dev": {"acme/lint": "^2.0"}}`))
	t.Chdir(dir)
	realDirectory := func(e *Env, _ map[string]string) { e.Chdir, e.Getwd = os.Chdir, os.Getwd }
	r := runApp(t, []string{"_complete", "-n", "-sbash", "-c3", "-ipico", "-iglobal", "-iremove"}, realDirectory, withEnv("COMPOSER_HOME", home))
	if r.code != 0 || r.stdout != "acme/tool\nacme/lint\n" {
		t.Fatalf("_complete global remove: code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}
