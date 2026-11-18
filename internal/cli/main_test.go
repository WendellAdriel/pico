package cli

import (
	"context"
	"os"
	"testing"
)

// TestMain lets the test binary stand in for Pico as the notifying process that installs detach.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == NotifyArgument {
		os.Exit(RunNotifier(context.Background(), os.Stdin))
	}
	os.Exit(m.Run())
}
