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

	"github.com/charmbracelet/x/ansi"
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
	return startPicoIn(t, "", nil, cols, args...)
}

// startPicoIn runs pico in dir with extra environment variables.
func startPicoIn(t *testing.T, dir string, env []string, cols uint16, args ...string) *session {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), picoBinary, args...) // #nosec G204 -- runs the binary built for this test.
	cmd.Dir = dir
	cmd.Env = picoEnv(append([]string{"TERM=xterm-256color"}, env...)...)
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

func TestPTYAmbiguousCommandSuggestsWhatPicoRuns(t *testing.T) {
	s := startPico(t, 40, "-n", "re")
	if code := s.exitCode(); code != 1 {
		t.Fatalf("code %d", code)
	}
	text := ansi.Strip(s.text())
	if !strings.Contains(text, "re matches several commands") || !strings.Contains(text, "› pico require") {
		t.Errorf("the card must list the commands Pico runs: %q", text)
	}
}

func TestPTYParentProjectPromptChangesDirectory(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	sub := filepath.Join(project, "src", "app")
	if err := os.MkdirAll(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "composer.json"), []byte(`{"name": "acme/app"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + root, "COMPOSER_HOME=" + filepath.Join(root, "home"), "COMPOSER_ALLOW_SUPERUSER=1"}
	for _, c := range []struct {
		answer string
		code   int
		want   string
	}{
		{"\r", 0, "acme/app"},
		{"n", 1, "composer.json not found"},
	} {
		s := startPicoIn(t, sub, env, 80, "config", "name")
		s.waitFor("enter choose")
		if _, err := s.ptmx.WriteString(c.answer); err != nil {
			t.Fatal(err)
		}
		if code := s.exitCode(); code != c.code || !strings.Contains(s.text(), c.want) {
			t.Errorf("answer %q exits %d, want %d with %q: %q", c.answer, code, c.code, c.want, s.text())
		}
	}
}

// Ctrl-C during a workspace run stops the members, starts no other, restores the cursor and exits 130.
func TestPTYCtrlCStopsAWorkspaceRun(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"pico.config.yaml":         "workspace: [apps/*]\n",
		"apps/one/composer.json":   `{"name": "acme/one", "version": "1.0.0", "scripts": {"wait": "sleep 30"}}`,
		"apps/two/composer.json":   `{"name": "acme/two", "version": "1.0.0", "scripts": {"wait": "sleep 30"}}`,
		"apps/three/composer.json": `{"name": "acme/three", "version": "1.0.0", "scripts": {"wait": "sleep 30"}}`,
	} {
		writeGateFile(t, filepath.Join(root, name), body)
	}
	env := []string{"HOME=" + root, "COMPOSER_HOME=" + filepath.Join(root, "home")}
	s := startPicoIn(t, root, env, 80, "ws", "--jobs", "2", "run", "wait")
	s.waitFor("running")
	started := time.Now()
	if _, err := s.ptmx.WriteString("\x03"); err != nil {
		t.Fatal(err)
	}
	if code := s.exitCode(); code != 130 || time.Since(started) > 10*time.Second {
		t.Fatalf("Ctrl-C exits %d after %s, want 130 at once: %q", code, time.Since(started), s.text())
	}
	text := s.text()
	if strings.LastIndex(text, "\x1b[?25h") < strings.LastIndex(text, "\x1b[?25l") {
		t.Errorf("the cursor stays hidden: %q", text)
	}
	plain := ansi.Strip(text)
	for _, want := range []string{"interrupted  ", "- apps/two", "0 succeeded  ·  2 interrupted  ·  1 skipped"} {
		if !strings.Contains(plain, want) {
			t.Errorf("output lacks %q:\n%s", want, plain)
		}
	}
}
