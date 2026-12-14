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

// Messages reach the terminal as ConsoleIO::sanitize leaves them, on every write path, so package
// metadata cannot retitle the window or clear the screen; status lines too since 2.11.4 (e6421fa5f).
func TestWritesSanitizeMessages(t *testing.T) {
	var out, err strings.Builder
	io := &IO{Out: &out, Err: &err, Verbosity: Normal, ErrTerminal: true, ErrDecorated: true, Width: 80}
	io.Write("a\x1b]0;title\x07b\x1b[2Jc\u009bd")
	io.StatusErrorAt(Normal, "s\x1b[31mt\x7f")
	io.WriteErrorInline("i\x08")
	io.WriteError("e\rf\r\ng")
	if want := "abcd\n"; out.String() != want {
		t.Errorf("stdout %q, want %q", out.String(), want)
	}
	if want := "\rst\x1b[K\nief\r\ng\n"; err.String() != want {
		t.Errorf("stderr %q, want %q", err.String(), want)
	}
}
