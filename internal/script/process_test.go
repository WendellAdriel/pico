package script

import (
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// noticeView keeps the cards a dispatch notifies.
type noticeView struct{ cards []ui.Card }

func (v *noticeView) Event(ui.Event)                     {}
func (v *noticeView) Message(ui.Verbosity, string)       {}
func (v *noticeView) Notice(_ ui.Verbosity, n ui.Notice) { v.cards = append(v.cards, n.Card) }
func (v *noticeView) Close(bool)                         {}

func TestFailureCardSaysWhatTheEventLeaves(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the scripts use sh")
	}
	tests := []struct {
		event, outcome string
		try            []string
	}{
		{"pre-install-cmd", "It ran before any change, so nothing changed.", []string{"pico install --no-scripts"}},
		{"post-update-cmd", "It ran after the changes, which stay in place.", []string{"pico install --no-scripts"}},
		{"pre-package-install", "The command stopped partway, and the changes made before it stay in place.", []string{"pico install --no-scripts"}},
		{"test", "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.event, func(t *testing.T) {
			scripts := phpjson.NewArray()
			scripts.SetString(tt.event, phpjson.List("exit 3"))
			view := &noticeView{}
			d := &Dispatcher{
				IO: &ui.IO{Out: io.Discard, Err: io.Discard, Verbosity: ui.Normal, View: view}, Scripts: scripts, Dir: t.TempDir(),
				Env: NewEnvironment(os.Environ()), RunScripts: true, Retry: "pico install --no-scripts",
				Stdout: io.Discard, Stderr: io.Discard,
			}
			if _, err := d.Dispatch(&Event{Name: tt.event}); err == nil {
				t.Fatal("the failing script returned no error")
			}
			if len(view.cards) != 1 {
				t.Fatalf("got %d cards, want 1", len(view.cards))
			}
			card := view.cards[0]
			if got := strings.Join(card.Body, "\n"); tt.outcome != "" && !strings.Contains(got, tt.outcome) || tt.outcome == "" && len(card.Body) != 1 {
				t.Errorf("body %q, want the outcome %q", got, tt.outcome)
			}
			if !slices.Equal(card.Try, tt.try) {
				t.Errorf("try %q, want %q", card.Try, tt.try)
			}
		})
	}
}
