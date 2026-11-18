package ui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

var slowMirror = Notice{
	Composer: "<warning>The mirror is slow</warning>",
	Card:     Card{Tone: ToneWarning, Title: "Slow mirror", Body: []string{"Downloads may take a while."}},
}

func TestNotifyDrawsACardOnlyOnAColorTerminal(t *testing.T) {
	var err strings.Builder
	o := &IO{Err: &err, ErrDecorated: true, Verbosity: Normal, Width: 80}
	o.Notify(Normal, slowMirror)
	if got := ansi.Strip(err.String()); !strings.Contains(got, "╭─ ! Slow mirror") || !strings.Contains(got, "│ Downloads may take a while. │") {
		t.Errorf("terminal:\n%s", got)
	}

	err.Reset()
	o.ErrDecorated = false
	o.Notify(Normal, slowMirror)
	if err.String() != "The mirror is slow\n" {
		t.Errorf("plain: %q", err.String())
	}
}

func TestTaggedLinesBecomeCardsOnAColorTerminal(t *testing.T) {
	var err strings.Builder
	o := &IO{Err: &err, ErrDecorated: true, Verbosity: Normal, Width: 80}
	o.WriteError("<warning>Deprecated option</warning>")
	if got := ansi.Strip(err.String()); !strings.Contains(got, "╭─ ! Warning") || !strings.Contains(got, "│ Deprecated option │") {
		t.Errorf("a tagged warning without Pico's wording must still be a card:\n%s", got)
	}
}

func TestCommandViewMergesTheWarningsOfAStep(t *testing.T) {
	o, view, err := newTestView(false)
	o.Emit(Event{Kind: EventResolving})
	o.Notify(Normal, slowMirror)
	o.Notify(Normal, Notice{Composer: "<warning>x</warning>", Card: Card{Tone: ToneWarning, Title: "Insecure repository", Body: []string{"127.0.0.1 is reached over http."}}})
	o.Emit(Event{Kind: EventLockWritten})
	view.Close(false)
	got := ansi.Strip(err.String())
	if strings.Count(got, "╭─") != 1 || !strings.Contains(got, "Slow mirror") || !strings.Contains(got, "Insecure repository") {
		t.Errorf("two warnings in one step must share one card:\n%s", got)
	}
}

func TestCommandViewShowsARepeatedWarningOnce(t *testing.T) {
	o, view, err := newTestView(false)
	o.Emit(Event{Kind: EventResolving})
	o.Notify(Normal, slowMirror)
	o.Emit(Event{Kind: EventLockWritten})
	o.Notify(Normal, slowMirror)
	view.Close(false)
	if got := ansi.Strip(err.String()); strings.Count(got, "Slow mirror") != 1 {
		t.Errorf("a warning shown once must not show again:\n%s", got)
	}
}

func TestCommandViewPutsOneBlankLineBetweenCards(t *testing.T) {
	o, view, err := newTestView(false)
	o.Emit(Event{Kind: EventResolving})
	o.Notify(Quiet, Notice{Composer: "<error>no</error>", Card: Card{Tone: ToneError, Title: "Failed"}})
	view.Close(true)
	o.Notify(Normal, Notice{Composer: "x", Card: Card{Tone: ToneNote, Title: "Restored"}})
	if got := ansi.Strip(err.String()); strings.Contains(got, "╯\n\n\n") || !strings.Contains(got, "╯\n\n  ╭─ i Restored") {
		t.Errorf("cards in a row must share one blank line:\n%q", got)
	}
}

func TestCommandViewDrawsAnErrorNoticeAsACard(t *testing.T) {
	o, view, err := newTestView(false)
	o.Emit(Event{Kind: EventPlatformChecked})
	o.Notify(Quiet, Notice{Composer: "<error>no</error>", Card: Card{Tone: ToneError, Title: "The lock file needs PHP 8.3", Try: []string{"pico update"}}})
	view.Close(true)
	got := ansi.Strip(err.String())
	if !strings.Contains(got, "✗ Lock file fits this platform") || !strings.Contains(got, "╭─ ✗ The lock file needs PHP 8.3") || !strings.Contains(got, "› pico update") {
		t.Errorf("view:\n%s", got)
	}
}

func TestCardOfFindsACardThroughWrapping(t *testing.T) {
	card := Card{Tone: ToneError, Title: "Disk full"}
	err := fmt.Errorf("writing vendor: %w", Explain(errors.New("no space left on device"), card))
	got, ok := CardOf(err)
	if !ok || got.Title != "Disk full" {
		t.Fatalf("CardOf = %+v, %v", got, ok)
	}
	if err.Error() != "writing vendor: no space left on device" {
		t.Errorf("Explain changed the message: %q", err.Error())
	}
}
