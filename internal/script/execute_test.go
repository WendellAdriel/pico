package script

import (
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/WendellAdriel/pico/internal/ui"
)

func pipedDispatcher(t *testing.T, ctx context.Context) *Dispatcher {
	t.Helper()
	return &Dispatcher{
		Ctx: ctx, IO: &ui.IO{Out: io.Discard, Err: io.Discard}, Dir: t.TempDir(), Env: NewEnvironment(os.Environ()),
		Stdout: io.Discard, Stderr: io.Discard,
	}
}

// The shell's child keeps the output pipe open after the shell ends, which must not hold the wait.
const lingeringChild = "sleep 5 && echo done"

func TestATimeoutStopsTheScriptAtOnce(t *testing.T) {
	d := pipedDispatcher(t, context.Background())
	d.Timeout = 1
	start := time.Now()
	_, err := d.execute(lingeringChild)
	var timeout *TimeoutError
	if !errors.As(err, &timeout) {
		t.Fatalf("got %v, want a timeout", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("the timeout returned after %s", elapsed)
	}
}

// A Ctrl-C that came before the script would never reach its shell, so the script must not start.
func TestACanceledRunStartsNoScript(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(SignalCause{os.Interrupt})
	d := pipedDispatcher(t, ctx)
	if _, err := d.execute("touch started"); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want the canceled context", err)
	}
	if _, err := os.Stat(filepath.Join(d.Dir, "started")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the script ran after the Ctrl-C: %v", err)
	}
}

// handleInterrupt makes the test handle SIGINT as Pico does, so scripts start with its default action even
// when the test started with SIGINT ignored.
func handleInterrupt(t *testing.T) {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt)
	t.Cleanup(func() { signal.Stop(signals) })
}

// A Ctrl-C that reached Pico just before the shell started never reaches the script, so Pico sends one after
// the grace, to the command the shell runs as well as the shell.
func TestACtrlCTheScriptMissedStillStopsIt(t *testing.T) {
	handleInterrupt(t)
	ctx, cancel := context.WithCancelCause(context.Background())
	d := pipedDispatcher(t, ctx)
	time.AfterFunc(100*time.Millisecond, func() { cancel(SignalCause{os.Interrupt}) })
	start := time.Now()
	if _, err := d.execute("sleep 30 && touch done"); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want the canceled context", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("the script ran on for %s after the Ctrl-C", elapsed)
	}
	if _, err := os.Stat(filepath.Join(d.Dir, "done")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the script went on after the Ctrl-C: %v", err)
	}
}

// A script that ends within the grace, as one that got the terminal's Ctrl-C does, gets no second signal.
func TestAScriptEndingWithinTheGraceGetsNoSecondCtrlC(t *testing.T) {
	handleInterrupt(t)
	ctx, cancel := context.WithCancelCause(context.Background())
	d := pipedDispatcher(t, ctx)
	time.AfterFunc(100*time.Millisecond, func() { cancel(SignalCause{os.Interrupt}) })
	if _, err := d.execute("sleep 0.5; touch done"); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want the canceled context", err)
	}
	if _, err := os.Stat(filepath.Join(d.Dir, "done")); err != nil {
		t.Errorf("Pico interrupted a script that was ending on its own: %v", err)
	}
}

// A Ctrl-C long after the script started reached it from the terminal; a second one would rerun a trap's
// cleanup, so Pico leaves the script to end on its own.
func TestALaterCtrlCGetsNoSecondSignal(t *testing.T) {
	handleInterrupt(t)
	ctx, cancel := context.WithCancelCause(context.Background())
	d := pipedDispatcher(t, ctx)
	time.AfterFunc(missedInterruptWindow+300*time.Millisecond, func() { cancel(SignalCause{os.Interrupt}) })
	if _, err := d.execute("sleep 2; touch done"); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want the canceled context", err)
	}
	if _, err := os.Stat(filepath.Join(d.Dir, "done")); err != nil {
		t.Errorf("Pico interrupted a script the terminal's Ctrl-C had reached: %v", err)
	}
}

func TestATerminateSignalStopsTheScript(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	d := pipedDispatcher(t, ctx)
	time.AfterFunc(200*time.Millisecond, func() { cancel(SignalCause{syscall.SIGTERM}) })
	start := time.Now()
	if _, err := d.execute(lingeringChild); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want the canceled context", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("the signal stopped the script after %s", elapsed)
	}
}
