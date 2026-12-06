package cli

import (
	"context"
	"os"
	"testing"

	"github.com/charmbracelet/x/term"
)

// childPicoEnv makes the test binary run as Pico, for the members pico workspace starts.
const childPicoEnv = "PICO_CLI_TEST_CHILD"

// TestMain lets the test binary stand in for Pico as the notifying process that installs detach, and as
// the Pico that workspace members run.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == NotifyArgument {
		os.Exit(RunNotifier(context.Background(), os.Stdin))
	}
	if os.Getenv(childPicoEnv) == "1" {
		executable, _ := os.Executable()
		os.Exit(New("1.2.3", "2026-11-09 12:00:00").Run(context.Background(), &Env{
			Args: os.Args, Executable: executable, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
			StdinTerminal: term.IsTerminal(os.Stdin.Fd()), StdoutTerminal: term.IsTerminal(os.Stdout.Fd()),
			StderrTerminal: term.IsTerminal(os.Stderr.Fd()),
		}))
	}
	os.Exit(m.Run())
}
