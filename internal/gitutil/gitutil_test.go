package gitutil

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A repository's configured fsmonitor command never runs for the git commands Pico runs (Composer edd5e626d).
func TestGitNeverStartsTheRepositoryFsmonitor(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "fsmonitor-ran")
	hook := filepath.Join(t.TempDir(), "fsmonitor.sh")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch '"+marker+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	environ := append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	for _, args := range [][]string{{"init", "-q"}, {"config", "core.fsmonitor", hook}} {
		cmd := exec.CommandContext(t.Context(), "git", args...) // #nosec G204 -- fixed git commands.
		cmd.Dir, cmd.Env = dir, environ
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	g := New(context.Background(), environ)
	if !g.AtLeast("2.31.0") {
		t.Skipf("git %s predates GIT_CONFIG_COUNT", g.Version)
	}
	if _, stderr, ok := g.Run(context.Background(), dir, "git", "status", "--porcelain"); !ok {
		t.Fatalf("git status failed: %s", stderr)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("git status ran the repository's fsmonitor command")
	}
}

func TestCleanEnvKeepsAConfiguredFsmonitorAndAppendsAfterOtherKeys(t *testing.T) {
	g := &Git{Version: "2.31.0", Environ: []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.fsmonitor", "GIT_CONFIG_VALUE_0=/x"}}
	g.disableFsmonitor()
	if count, _ := LookupEnv(g.Environ, "GIT_CONFIG_COUNT"); count != "1" {
		t.Fatalf("GIT_CONFIG_COUNT = %q, want the caller's own core.fsmonitor kept", count)
	}
	g = &Git{Version: "2.31.0", Environ: []string{"GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=a.b", "GIT_CONFIG_VALUE_0=1", "GIT_CONFIG_KEY_1=c.d", "GIT_CONFIG_VALUE_1=2"}}
	g.disableFsmonitor()
	for name, want := range map[string]string{"GIT_CONFIG_COUNT": "3", "GIT_CONFIG_KEY_2": "core.fsmonitor", "GIT_CONFIG_VALUE_2": "false", "GIT_CONFIG_KEY_0": "a.b"} {
		if got, _ := LookupEnv(g.Environ, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	g = &Git{Version: "2.30.9"}
	g.disableFsmonitor()
	if _, ok := LookupEnv(g.Environ, "GIT_CONFIG_COUNT"); ok {
		t.Error("git 2.30 got GIT_CONFIG_COUNT")
	}
}
