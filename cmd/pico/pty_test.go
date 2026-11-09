//go:build !windows

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
)

var picoBinary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "pico-pty")
	if err != nil {
		panic(err)
	}
	picoBinary = filepath.Join(dir, "pico")
	build := exec.CommandContext(context.Background(), "go", "build", "-o", picoBinary, ".") // #nosec G204 -- builds this package.
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// picoEnv drops the variables that would change colors or width, so each test sets its own.
func picoEnv(extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "COLUMNS", "NO_COLOR", "COLORTERM", "TERM", "SHELL_VERBOSITY", "COMPOSER_NO_INTERACTION", "GITHUB_ACTIONS":
			continue
		}
		env = append(env, kv)
	}
	return append(env, extra...)
}

type session struct {
	t      *testing.T
	ptmx   *os.File
	cmd    *exec.Cmd
	mu     sync.Mutex
	output bytes.Buffer
	exited chan error
	// read closes when the reader has copied everything the child wrote.
	read chan struct{}
}

func startPico(t *testing.T, cols uint16, args ...string) *session {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), picoBinary, args...) // #nosec G204 -- runs the binary built for this test.
	cmd.Env = picoEnv("TERM=xterm-256color")
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 24, Cols: cols})
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	s := &session{t: t, ptmx: ptmx, cmd: cmd, exited: make(chan error, 1), read: make(chan struct{})}
	go func() {
		defer close(s.read)
		buf := make([]byte, 4096)
		for {
			n, err := ptmx.Read(buf)
			s.mu.Lock()
			s.output.Write(buf[:n])
			s.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	go func() { s.exited <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = ptmx.Close()
	})
	return s
}

func (s *session) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.output.String()
}

func (s *session) waitFor(want string) {
	s.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(s.text(), want) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.t.Fatalf("timed out waiting for %q in %q", want, s.text())
}

func (s *session) exitCode() int {
	s.t.Helper()
	select {
	case err := <-s.exited:
		// On Linux the PTY reports EIO once the child is gone and its output is drained.
		select {
		case <-s.read:
		case <-time.After(5 * time.Second):
			s.t.Fatalf("output still unread after pico exited: %q", s.text())
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode()
		}
		if err != nil {
			s.t.Fatal(err)
		}
		return 0
	case <-time.After(15 * time.Second):
		s.t.Fatalf("pico did not exit: %q", s.text())
		return -1
	}
}

func TestPTYUnknownCommandOffersTheAlternative(t *testing.T) {
	s := startPico(t, 80, "instll")
	s.waitFor("instead?")
	if _, err := s.ptmx.WriteString("n\r"); err != nil {
		t.Fatal(err)
	}
	if code := s.exitCode(); code != 1 {
		t.Errorf("declining exits %d, want 1: %q", code, s.text())
	}
}

func TestPTYCtrlCInAPromptExits130(t *testing.T) {
	s := startPico(t, 80, "instll")
	s.waitFor("instead?")
	if _, err := s.ptmx.WriteString("\x03"); err != nil {
		t.Fatal(err)
	}
	if code := s.exitCode(); code != 130 {
		t.Errorf("Ctrl-C exits %d, want 130: %q", code, s.text())
	}
}

func TestPTYInterruptSignalExits130(t *testing.T) {
	s := startPico(t, 80, "instll")
	s.waitFor("instead?")
	if err := s.cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	if code := s.exitCode(); code != 130 {
		t.Errorf("SIGINT exits %d, want 130: %q", code, s.text())
	}
}

func TestPTYTerminateSignalExits143(t *testing.T) {
	s := startPico(t, 80, "instll")
	s.waitFor("instead?")
	if err := s.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if code := s.exitCode(); code != 143 {
		t.Errorf("SIGTERM exits %d, want 143: %q", code, s.text())
	}
}

func TestPTYColorsFollowTheTerminal(t *testing.T) {
	colored := startPico(t, 80, "list")
	if code := colored.exitCode(); code != 0 || !strings.Contains(colored.text(), "\x1b[") {
		t.Errorf("code %d, terminal output without colors: %.200q", code, colored.text())
	}
	plain := startPico(t, 80, "--no-ansi", "list")
	if code := plain.exitCode(); code != 0 || strings.Contains(plain.text(), "\x1b[") {
		t.Errorf("code %d, --no-ansi output with colors: %.200q", code, plain.text())
	}
}

func TestPipedOutputHasNoColors(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), picoBinary, "list") // #nosec G204 -- runs the binary built for this test.
	cmd.Env = picoEnv("TERM=xterm-256color")
	out, err := cmd.Output()
	if err != nil || bytes.Contains(out, []byte("\x1b[")) || !bytes.Contains(out, []byte("╭─ Dependencies ─")) {
		t.Errorf("err %v, output %.200q", err, out)
	}
}

func TestPTYNarrowTerminalShortensSuggestions(t *testing.T) {
	s := startPico(t, 40, "-n", "re")
	if code := s.exitCode(); code != 1 {
		t.Fatalf("code %d", code)
	}
	// Symfony cuts each suggestion to the terminal width minus 10 columns.
	if !strings.Contains(s.text(), "require    Adds required pa...") {
		t.Errorf("suggestions not cut to 30 columns: %q", s.text())
	}
}
