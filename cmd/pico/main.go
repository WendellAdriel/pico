// Command pico is a Composer-compatible PHP package manager.
package main

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"syscall"

	"github.com/charmbracelet/x/term"

	"github.com/WendellAdriel/pico/internal/cli"
	"github.com/WendellAdriel/pico/internal/script"
)

// version and date are set at build time with -ldflags "-X main.version=... -X main.date=...".
var (
	version = "dev"
	date    = ""
)

// gcPercent is Pico's default GOGC: resolution runs about 5 ms faster than at Go's 100 for about 6 MB
// more memory. A GOGC environment variable still wins.
const gcPercent = 150

// shellPWD is $PWD as the shell set it, which scripts and other child processes keep, as under Composer.
var shellPWD string

// physicalWorkingDir points $PWD at the working directory with symlinks resolved. PHP's getcwd() resolves
// them, so Composer's paths do too; Go's Getwd and filepath.Abs return $PWD as the shell set it, such as
// /tmp/app where macOS's real path is /private/tmp/app, and autoload files would then hold absolute paths.
func physicalWorkingDir() {
	shellPWD = os.Getenv("PWD")
	if shellPWD == "" {
		return
	}
	if resolved, err := filepath.EvalSymlinks(shellPWD); err == nil && resolved != shellPWD {
		_ = os.Setenv("PWD", resolved)
	}
}

// childEnviron is the environment for the processes Pico starts, with the shell's $PWD.
func childEnviron() []string {
	env := os.Environ()
	if shellPWD == "" {
		return env
	}
	for i, kv := range env {
		if strings.HasPrefix(kv, "PWD=") {
			env[i] = "PWD=" + shellPWD
		}
	}
	return env
}

func main() {
	if startedAsPHP() {
		os.Exit(runShim())
	}
	if _, set := os.LookupEnv("GOGC"); !set {
		debug.SetGCPercent(gcPercent)
	}
	physicalWorkingDir()
	if len(os.Args) == 2 && os.Args[1] == cli.NotifyArgument {
		os.Exit(cli.RunNotifier(context.Background(), os.Stdin))
	}
	stop := startProfile()
	code := run()
	stop()
	os.Exit(code)
}

func run() int {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)
	// A signal cancels the run and decides the exit code, 128 plus its number as shells report it.
	var received atomic.Int64
	go func() {
		select {
		case sig := <-signals:
			if number, ok := sig.(syscall.Signal); ok {
				received.Store(int64(number))
			}
			cancel(script.SignalCause{Signal: sig})
		case <-ctx.Done():
		}
	}()

	width := 0
	if w, _, err := term.GetSize(os.Stdout.Fd()); err == nil {
		width = w
	} else if w, _, err := term.GetSize(os.Stderr.Fd()); err == nil {
		width = w
	}
	executable, _ := os.Executable()
	code := cli.New(version, date).Run(ctx, &cli.Env{
		Args:           os.Args,
		Executable:     executable,
		Stdin:          os.Stdin,
		Stdout:         os.Stdout,
		Stderr:         os.Stderr,
		StdinTerminal:  term.IsTerminal(os.Stdin.Fd()),
		StdoutTerminal: term.IsTerminal(os.Stdout.Fd()),
		StderrTerminal: term.IsTerminal(os.Stderr.Fd()),
		Width:          width,
		Environ:        childEnviron,

		DetachNotifications: true,
	})
	if number := received.Load(); number > 0 {
		return 128 + int(number)
	}
	return code
}
