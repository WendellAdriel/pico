//go:build linux || darwin

package banner

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// The PTY tests run this test binary again as the banner's program, attached to a pseudo-terminal that the
// test plays the part of.
const helperScenario = "PICO_BANNER_PTY_SCENARIO"

func TestMain(m *testing.M) {
	if scenario := os.Getenv(helperScenario); scenario != "" {
		os.Exit(runScenario(scenario))
	}
	os.Exit(m.Run())
}

// runScenario shows the banner, then reports how long it took, whether the terminal settings came back,
// and how many bytes were left unread for the next program.
func runScenario(scenario string) int {
	fd := int(os.Stdin.Fd())
	if scenario == "background" {
		return runInBackground(fd)
	}
	if scenario == "short" {
		_ = unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Row: 10, Col: 100})
	}
	before, err := unix.IoctlGetTermios(fd, getTermios)
	if err != nil {
		fmt.Println("no terminal:", err)
		return 2
	}
	start := time.Now()
	Show(context.Background(), Options{In: os.Stdin, Out: os.Stdout, Width: 100, Version: "0.1.0", Animate: !strings.HasPrefix(scenario, "late-static")})
	elapsed := time.Since(start)
	after, _ := unix.IoctlGetTermios(fd, getTermios)
	t := &terminal{fd: fd}
	raw := *after
	raw.Lflag &^= unix.ICANON | unix.ECHO
	_ = unix.IoctlSetTermios(fd, setTermios, &raw)
	left := len(t.read(300 * time.Millisecond))
	_ = unix.IoctlSetTermios(fd, setTermios, after)
	// macOS sets PENDIN itself when a terminal goes back to canonical mode, and clears it on the next read.
	before.Lflag &^= unix.PENDIN
	after.Lflag &^= unix.PENDIN
	fmt.Printf("\nRESULT elapsed=%d restored=%v left=%d\n", elapsed.Milliseconds(), *before == *after, left)
	return 0
}

// runInBackground hands the terminal to another process group, as a shell does for "pico --version &", then
// shows the banner. Changing the terminal from there would stop this process.
func runInBackground(fd int) int {
	sleeper := exec.CommandContext(context.Background(), "sleep", "10")
	sleeper.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := sleeper.Start(); err != nil {
		fmt.Println("no sleeper:", err)
		return 2
	}
	defer func() { _ = sleeper.Process.Kill() }()
	signal.Ignore(syscall.SIGTTOU)
	err := unix.IoctlSetPointerInt(fd, unix.TIOCSPGRP, sleeper.Process.Pid)
	signal.Reset(syscall.SIGTTOU)
	if err != nil {
		fmt.Println("no foreground change:", err)
		return 2
	}
	Show(context.Background(), Options{In: os.Stdin, Out: os.Stdout, Width: 100, Version: "0.1.0", Animate: true})
	fmt.Println("\nRESULT background")
	return 0
}

type ptyRun struct {
	mu  sync.Mutex
	out bytes.Buffer
}

func (r *ptyRun) output() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.out.String()
}

// runBanner starts the scenario on a pseudo-terminal. answer runs once the queries arrive, with a writer
// to the program's keyboard.
func runBanner(t *testing.T, scenario string, answer func(keyboard *os.File)) (string, int64, bool, int) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^$") // #nosec G204 G702 -- reruns this test binary.
	cmd.Env = append(os.Environ(), helperScenario+"="+scenario, "TERM=xterm-256color")
	terminal, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 40, Cols: 100})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = terminal.Close() }()
	run := &ptyRun{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			n, err := terminal.Read(buf)
			run.mu.Lock()
			run.out.Write(buf[:n])
			run.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	for !strings.Contains(run.output(), "\x1b[c") {
		select {
		case <-done:
			t.Fatalf("the banner sent no queries:\n%q", run.output())
		case <-time.After(5 * time.Millisecond):
		}
	}
	answer(terminal)
	_ = cmd.Wait()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
	out := run.output()
	var elapsed int64
	var restored bool
	var left int
	i := strings.LastIndex(out, "RESULT ")
	if i < 0 {
		t.Fatalf("no result:\n%q", out)
	}
	if _, err := fmt.Sscanf(out[i:], "RESULT elapsed=%d restored=%t left=%d", &elapsed, &restored, &left); err != nil {
		t.Fatalf("result %q: %v", out[i:], err)
	}
	return out, elapsed, restored, left
}

const sixelTerminal = "\x1b]11;rgb:0a0a/0a0a/1212\x1b\\\x1b[6;19;9t\x1b[?62;4c"

// A key, Ctrl-C included, skips the animation to its last frame and is not passed on.
func TestAKeySkipsTheAnimation(t *testing.T) {
	for _, key := range []string{"x", "\x03"} {
		out, elapsed, restored, left := runBanner(t, "animate", func(keyboard *os.File) {
			_, _ = keyboard.WriteString(sixelTerminal)
			time.Sleep(300 * time.Millisecond)
			_, _ = keyboard.WriteString(key)
		})
		if elapsed > 1500 || !restored || left != 0 {
			t.Errorf("key %q: took %d ms, restored %v, %d bytes left unread", key, elapsed, restored, left)
		}
		if !strings.Contains(out, "\x1bP0;1;0q") || !strings.Contains(out, "picophp.dev") || !strings.Contains(out, "\x1b[?25h") {
			t.Errorf("key %q: the sixel banner did not finish:\n%q", key, out[:min(len(out), 300)])
		}
	}
}

// A terminal that answers after the deadline gets the text banner, and its late reply never reaches the
// next program as typed input: one that answered nothing in time has 400 ms, one that answered part of
// the queries has a second.
func TestALateReplyIsNotLeftAsInput(t *testing.T) {
	cases := []struct {
		name        string
		first       string
		rest        time.Duration
		least, most int64
	}{
		{"silent until 350 ms", "", 350 * time.Millisecond, 300, 700},
		{"device attributes at 700 ms", "\x1b]11;rgb:0a0a/0a0a/1212\x1b\\", 700 * time.Millisecond, 650, 1200},
	}
	for _, c := range cases {
		out, elapsed, restored, left := runBanner(t, "late-static", func(keyboard *os.File) {
			_, _ = keyboard.WriteString(c.first)
			time.Sleep(c.rest)
			_, _ = keyboard.WriteString(strings.TrimPrefix(sixelTerminal, c.first))
		})
		if elapsed < c.least || elapsed > c.most || !restored || left != 0 {
			t.Errorf("%s: took %d ms, restored %v, %d bytes left unread", c.name, elapsed, restored, left)
		}
		if strings.Contains(out, "\x1bP0;1;0q") || !strings.Contains(out, "▛") {
			t.Errorf("%s: want the text banner:\n%q", c.name, out[:min(len(out), 300)])
		}
	}
}

// A terminal too short for the banner gets none, since drawing it would scroll its frames apart.
func TestAShortTerminalGetsNoBanner(t *testing.T) {
	out, _, restored, left := runBanner(t, "short", func(keyboard *os.File) {
		_, _ = keyboard.WriteString(sixelTerminal)
	})
	if !restored || left != 0 || strings.Contains(out, "\x1bP0;1;0q") || strings.Contains(out, "picophp.dev") {
		t.Errorf("restored %v, %d bytes left unread, output:\n%q", restored, left, out[:min(len(out), 300)])
	}
}

// In the background, as "pico --version &", the banner leaves the terminal alone and draws the text
// banner without asking, instead of stopping Pico.
func TestTheBannerDoesNotStopABackgroundRun(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$") // #nosec G204 G702 -- reruns this test binary.
	cmd.Env = append(os.Environ(), helperScenario+"=background", "TERM=xterm-256color")
	terminal, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 40, Cols: 100})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = terminal.Close() }()
	var out bytes.Buffer
	read := make(chan struct{})
	go func() {
		defer close(read)
		_, _ = out.ReadFrom(terminal)
	}()
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("the background run failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the banner stopped the background run")
	}
	// The reader stops once it has drained what the child wrote; closing the terminal first could drop it.
	select {
	case <-read:
	case <-time.After(2 * time.Second):
		_ = terminal.Close()
		<-read
	}
	if s := out.String(); !strings.Contains(s, "RESULT background") || strings.Contains(s, "\x1b[c") || !strings.Contains(s, "▛") {
		t.Errorf("want the text banner without queries:\n%q", s)
	}
}

// A late reply that arrives during the animation is not a key, so the animation plays on.
func TestALateReplyDoesNotSkipTheAnimation(t *testing.T) {
	_, elapsed, restored, left := runBanner(t, "animate", func(keyboard *os.File) {
		time.Sleep(200 * time.Millisecond)
		_, _ = keyboard.WriteString(sixelTerminal)
	})
	if elapsed < 2500 || !restored || left != 0 {
		t.Errorf("took %d ms, restored %v, %d bytes left unread", elapsed, restored, left)
	}
}
