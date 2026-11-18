package ui

import (
	"strings"
	"testing"
)

// A status line redraws in place on a wide color terminal, and prints line by line everywhere else
// (Phase 9 kickoff decision 6).
func TestStatusErrorAt(t *testing.T) {
	tests := []struct {
		name                string
		terminal, decorated bool
		width               int
		want                string
	}{
		{"terminal", true, true, 80, "\rpass 1\x1b[K\rpass 2\x1b[K\ndone\n"},
		{"piped", false, false, 80, "pass 1\npass 2\ndone\n"},
		{"no colors", true, false, 80, "pass 1\npass 2\ndone\n"},
		{"narrow", true, true, 6, "pass 1\npass 2\ndone\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var err strings.Builder
			io := &IO{Err: &err, Verbosity: Normal, ErrTerminal: test.terminal, ErrDecorated: test.decorated, Width: test.width}
			io.StatusErrorAt(Normal, "pass 1")
			io.StatusErrorAt(Normal, "pass 2")
			io.StatusErrorAt(Debug, "hidden")
			io.WriteError("done")
			if err.String() != test.want {
				t.Errorf("got %q, want %q", err.String(), test.want)
			}
		})
	}
}
