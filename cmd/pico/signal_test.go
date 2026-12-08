package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A signal sent to a piped Pico, with no terminal to deliver it to the script too, reaches the script Pico
// runs, directly or in a workspace member: the script's trap runs and Pico exits with 128 plus the signal.
func TestSignalsReachScriptsWithoutATerminal(t *testing.T) {
	// The trap writes where the test can read it and stops sleep; wait lets bash run the trap while sleep runs.
	script := `trap 'kill $! 2>/dev/null; echo trapped >> \"$TRACE\"; exit 3' TERM INT; echo started >> \"$TRACE\"; sleep 30 & wait`
	for _, test := range []struct {
		name   string
		signal syscall.Signal
		args   []string
	}{
		{"pico run, SIGTERM", syscall.SIGTERM, []string{"run", "wait"}},
		{"pico run, SIGINT", syscall.SIGINT, []string{"run", "wait"}},
		{"a workspace member, SIGTERM", syscall.SIGTERM, []string{"ws", "run", "wait"}},
		{"a workspace member, SIGINT", syscall.SIGINT, []string{"ws", "run", "wait"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			project := root
			if test.args[0] == "ws" {
				writeGateFile(t, filepath.Join(root, "pico.config.yaml"), "workspace: [apps/*]\n")
				project = filepath.Join(root, "apps", "one")
			}
			writeGateFile(t, filepath.Join(project, "composer.json"), `{"name": "acme/one", "version": "1.0.0", "scripts": {"wait": "`+script+`"}}`)
			trace := filepath.Join(root, "trace")
			cmd := exec.CommandContext(context.Background(), picoBinary, test.args...) // #nosec G204 -- runs the binary built for this test.
			cmd.Dir = root
			cmd.Env = picoEnv("HOME="+root, "COMPOSER_HOME="+filepath.Join(root, "home"), "TRACE="+trace)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cmd.Process.Kill() })
			waitForFile(t, trace, "started")
			sent := time.Now()
			if err := cmd.Process.Signal(test.signal); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != 128+int(test.signal) {
					t.Errorf("pico exited with %v, want %d", err, 128+int(test.signal))
				}
			case <-time.After(10 * time.Second):
				t.Fatal("pico still runs 10 s after the signal")
			}
			if data, _ := os.ReadFile(trace); !strings.Contains(string(data), "trapped") { // #nosec G304 -- the test's own file.
				t.Errorf("the script's trap did not run (%s after the signal): %q", time.Since(sent), data)
			}
		})
	}
}

// waitForFile waits until path holds want.
func waitForFile(t *testing.T, path, want string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil && strings.Contains(string(data), want) { // #nosec G304 -- the test's own file.
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q in %s", want, path)
}
