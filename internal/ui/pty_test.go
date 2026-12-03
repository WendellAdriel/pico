//go:build linux || darwin

package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// The PTY tests run this test binary again as the program under test, attached to a pseudo-terminal.
const helperScenario = "PICO_UI_PTY_SCENARIO"

func TestMain(m *testing.M) {
	if scenario := os.Getenv(helperScenario); scenario != "" {
		os.Exit(runScenario(scenario))
	}
	os.Exit(m.Run())
}

func terminalIO() *IO {
	return &IO{In: os.Stdin, Out: os.Stdout, Err: os.Stderr, OutDecorated: true, ErrDecorated: true,
		Verbosity: Normal, Interactive: true, Terminal: true}
}

func runScenario(scenario string) int {
	o := terminalIO()
	ctx := context.Background()
	before, err := terminalSettings()
	if err != nil {
		fmt.Println("no terminal:", err)
		return 2
	}
	defer func() {
		after, _ := terminalSettings()
		restored := after != nil && *before == *after
		fmt.Printf("restored=%v\n", restored)
		if !restored {
			fmt.Printf("before=%+v\nafter=%+v\n", before, after)
		}
	}()
	switch scenario {
	case "confirm":
		ok, err := o.Confirm(ctx, Question{Composer: "Continue? "}, false)
		fmt.Printf("answer=%v err=%v\n", ok, err)
	case "secret":
		answer, err := o.AskSecret(ctx, Question{Composer: "Token: "})
		fmt.Printf("length=%d err=%v\n", len(answer), err)
	case "cancel":
		_, err := o.Ask(ctx, Question{Composer: "Name: "}, "")
		fmt.Printf("canceled=%v\n", errors.Is(err, ErrCanceled))
	case "select":
		answer, err := o.Choose(ctx, Question{Composer: "Trust? [y,n,d,?] ", Title: "Trust acme/plugin?", Initial: "d", Choices: []Choice{
			{Key: "y", Label: "Yes, allow it"}, {Key: "n", Label: "No, block it"}, {Key: "d", Label: "Not this time"},
		}}, "?")
		fmt.Printf("answer=%s err=%v\n", answer, err)
	case "input":
		answer, err := o.Ask(ctx, Question{Composer: "Constraint? ", Title: "Which constraint?"}, "*")
		fmt.Printf("answer=%s err=%v\n", answer, err)
	case "input-secret":
		answer, err := o.AskSecret(ctx, Question{Composer: "Token: ", Title: "GitHub token"})
		fmt.Printf("length=%d err=%v\n", len(answer), err)
	case "progress":
		p := o.StartProgress(ctx, "Downloading", 100)
		for range 100 {
			p.Add(1)
			time.Sleep(30 * time.Millisecond)
		}
		p.Finish()
		fmt.Println("finished")
	case "live", "live-interrupt":
		return liveScenario(ctx, o, scenario == "live-interrupt", 150*time.Millisecond)
	case "live-fast":
		return liveScenario(ctx, o, false, 0)
	}
	return 0
}

// liveScenario draws an install with the live status line. Interrupted, it stops at the first package
// and waits for Ctrl-C, as an install does while it downloads.
func liveScenario(ctx context.Context, o *IO, interrupted bool, pause time.Duration) int {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	view := NewCommandView(o, "install")
	view.StartLive(ctx)
	o.View = view
	o.Emit(Event{Kind: EventPackageOperations, Installs: 3})
	for i, name := range []string{"acme/a", "acme/b", "acme/c"} {
		if interrupted && i == 1 {
			fmt.Fprintln(os.Stderr, "waiting")
			<-ctx.Done()
			view.Close(true)
			o.View = nil
			fmt.Println("canceled")
			return 130
		}
		time.Sleep(pause)
		o.Emit(Event{Kind: EventPackageOperation, Row: PackageRow{Action: ActionInstall, Name: name, To: "1.0.0"}})
	}
	o.Emit(Event{Kind: EventAutoload})
	view.Close(false)
	o.View = nil
	fmt.Println("finished")
	return 0
}

// terminalSettings reads stdin's terminal settings. PENDIN is a status bit the kernel sets when a
// terminal returns to line mode with typed input pending (macOS does after a prompt), not a setting.
func terminalSettings() (*unix.Termios, error) {
	settings, err := unix.IoctlGetTermios(int(os.Stdin.Fd()), getTermios)
	if err != nil {
		return nil, err
	}
	settings.Lflag &^= unix.PENDIN
	return settings, nil
}

// terminal is a running scenario and everything it has written so far.
type terminal struct {
	t      *testing.T
	ptmx   *os.File
	cmd    *exec.Cmd
	mu     sync.Mutex
	output bytes.Buffer
	done   chan struct{}
}

func startScenario(t *testing.T, scenario string, cols uint16) *terminal {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^$") // #nosec G204 G702 -- reruns this test binary.
	cmd.Env = append(os.Environ(), helperScenario+"="+scenario, "TERM=xterm-256color")
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 24, Cols: cols})
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	term := &terminal{t: t, ptmx: ptmx, cmd: cmd, done: make(chan struct{})}
	go func() {
		defer close(term.done)
		buf := make([]byte, 4096)
		for {
			n, err := ptmx.Read(buf)
			term.mu.Lock()
			term.output.Write(buf[:n])
			term.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = ptmx.Close()
		_ = cmd.Wait()
	})
	return term
}

func (term *terminal) text() string {
	term.mu.Lock()
	defer term.mu.Unlock()
	return term.output.String()
}

func (term *terminal) waitFor(want string) {
	term.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(term.text(), want) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	term.t.Fatalf("timed out waiting for %q in %q", want, term.text())
}

func (term *terminal) send(keys string) {
	term.t.Helper()
	if _, err := term.ptmx.WriteString(keys); err != nil {
		term.t.Fatal(err)
	}
}

func TestPTYConfirmTakesAnAnswerAndRestoresTheTerminal(t *testing.T) {
	term := startScenario(t, "confirm", 80)
	term.waitFor("Continue?")
	term.send("y\r")
	term.waitFor("answer=true err=<nil>")
	term.waitFor("restored=true")
}

func TestPTYSecretIsNeverEchoed(t *testing.T) {
	term := startScenario(t, "secret", 80)
	term.waitFor("Token:")
	term.send("s3cret\r")
	term.waitFor("length=6 err=<nil>")
	term.waitFor("restored=true")
	if strings.Contains(term.text(), "s3cret") {
		t.Fatalf("the secret reached the terminal: %q", term.text())
	}
}

func TestPTYCtrlCCancelsAPrompt(t *testing.T) {
	term := startScenario(t, "cancel", 80)
	term.waitFor("Name:")
	term.send("half\x03")
	term.waitFor("canceled=true")
	term.waitFor("restored=true")
}

func TestPTYSelectMovesWithArrowsAndKeys(t *testing.T) {
	arrows := startScenario(t, "select", 80)
	arrows.waitFor("enter choose")
	arrows.send("\x1b[B\r")
	arrows.waitFor("answer=y err=<nil>")
	arrows.waitFor("restored=true")
	if text := ansi.Strip(arrows.text()); !strings.Contains(text, "✓ Trust acme/plugin?  Yes, allow it") {
		t.Errorf("the answered select should collapse to one line: %q", text)
	}

	key := startScenario(t, "select", 80)
	key.waitFor("enter choose")
	key.send("n")
	key.waitFor("answer=n err=<nil>")
	key.waitFor("restored=true")
}

func TestPTYInputTakesTextOrTheDefault(t *testing.T) {
	typed := startScenario(t, "input", 80)
	typed.waitFor("Which constraint?")
	typed.send("^2.0\r")
	typed.waitFor("answer=^2.0 err=<nil>")
	typed.waitFor("restored=true")

	empty := startScenario(t, "input", 80)
	empty.waitFor("Which constraint?")
	empty.send("\r")
	empty.waitFor("answer=* err=<nil>")
	if text := ansi.Strip(empty.text()); !strings.Contains(text, "✓ Which constraint?  *") {
		t.Errorf("the answered input should show the default: %q", text)
	}
}

func TestPTYPicoSecretIsNeverEchoed(t *testing.T) {
	term := startScenario(t, "input-secret", 80)
	term.waitFor("GitHub token")
	term.send("s3cret\r")
	term.waitFor("length=6 err=<nil>")
	term.waitFor("restored=true")
	if text := term.text(); strings.Contains(text, "s3cret") || !strings.Contains(ansi.Strip(text), "hidden") {
		t.Fatalf("the secret reached the terminal: %q", text)
	}
}

func TestPTYProgressFollowsTheTerminalWidth(t *testing.T) {
	narrow := startScenario(t, "progress", 24)
	narrow.waitFor("finished")
	if text := narrow.text(); strings.Contains(text, "░") || !strings.Contains(text, "Downloading   1%") {
		t.Errorf("a narrow terminal should get the percentage alone: %q", text)
	}

	resized := startScenario(t, "progress", 24)
	resized.waitFor("Downloading")
	if err := pty.Setsize(resized.ptmx, &pty.Winsize{Rows: 24, Cols: 100}); err != nil {
		t.Fatal(err)
	}
	resized.waitFor("finished")
	if !strings.Contains(resized.text(), "░") {
		t.Errorf("the bar did not appear after the terminal grew: %q", resized.text())
	}
}

func TestPTYLiveViewLeavesTheSummaryAndRestoresTheTerminal(t *testing.T) {
	term := startScenario(t, "live", 80)
	term.waitFor("Installing packages")
	term.waitFor("finished")
	term.waitFor("restored=true")
	text := ansi.Strip(term.text())
	for _, want := range []string{"pico", "Changes", "acme/a", "acme/c", "Autoloader generated", "3 installed  ·  "} {
		if !strings.Contains(text, want) {
			t.Errorf("the live view lost %q: %q", want, text)
		}
	}
}

// A line inserted before Bubble Tea's first frame goes to the screen's top, after a move to its bottom row.
func TestPTYLiveViewKeepsWhatTheTerminalShowed(t *testing.T) {
	for _, scenario := range []string{"live", "live-fast"} {
		term := startScenario(t, scenario, 80)
		term.waitFor("restored=true")
		if bottom := ansi.CursorDown(23); strings.Contains(term.text(), bottom) {
			t.Errorf("%s inserted lines at the top of the screen: %q", scenario, term.text())
		}
	}
}

func TestPTYCtrlCStopsTheLiveView(t *testing.T) {
	term := startScenario(t, "live-interrupt", 80)
	term.waitFor("waiting")
	term.send("\x03")
	term.waitFor("canceled")
	term.waitFor("restored=true")
	if strings.Contains(term.text(), "installed  ·  ") {
		t.Errorf("an interrupted install printed a summary: %q", term.text())
	}
}
