//go:build !windows

package script

import (
	"context"
	"errors"
	"io"
	"os"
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
