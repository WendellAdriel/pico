package ui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// HoldWarnings keeps warning and note cards back until the command prints its header, so the header is the first
// thing a color terminal shows (decision 0016). Any other output prints them first, so none is lost.
func (o *IO) HoldWarnings() {
	if !o.DrawsCards() {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.holding = true
}

// WriteHeader prints a command's header line, as markup such as Header returns, on stdout after a blank
// line, then the warnings held back for it.
func (o *IO) WriteHeader(header string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.pendingHeader = ""
	o.writeHeaderLocked(header)
}

// PendHeader sets the header for a command Pico finds only once plugins load. It prints before the first
// output, such as a plugin's as it activates, unless the command prints its own header first.
func (o *IO) PendHeader(header string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.headed {
		o.pendingHeader = header
	}
}

// DropHeader forgets the pending header, as when the name matches no command.
func (o *IO) DropHeader() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.pendingHeader = ""
}

// FlushHeader prints the pending header, for output written past IO, such as the plugin host's.
func (o *IO) FlushHeader() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.pendingHeader != "" {
		o.releaseHeld()
	}
}

// writeHeaderLocked prints the header and the held warnings. The caller holds o.mu.
func (o *IO) writeHeaderLocked(header string) {
	// A run prints one header: a pending header printed while plugins loaded already counts.
	if o.Verbosity <= Quiet || o.headed {
		o.releaseHeld()
		return
	}
	o.endStatus()
	o.holding = false
	o.afterCard = false
	o.headed = true
	line := Format(header, o.OutDecorated)
	if o.Width > 0 {
		line = ansi.Truncate(line, o.Width-1, "…")
	}
	write(o.Out, "\n"+line+"\n")
	o.headerLast = true
	o.releaseHeld()
}

// ReleaseWarnings prints the warnings still held, as when a command ends without a header.
func (o *IO) ReleaseWarnings() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.holding = false
	o.releaseHeld()
}

// TakeWarnings stops holding and hands the held warnings to a view that draws them after its header.
func (o *IO) TakeWarnings() []Card {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.holding = false
	cards := o.held
	o.held = nil
	return cards
}

// hold keeps a warning or note card back while the header is pending. It reports false for anything else.
func (o *IO) hold(v Verbosity, card Card) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.holding || (card.Tone != ToneWarning && card.Tone != ToneNote) || v >= Verbose {
		return false
	}
	o.held = append(o.held, card)
	return true
}

// releaseHeld prints the pending header, if any, then the held warnings. The caller holds o.mu.
func (o *IO) releaseHeld() {
	if header := o.pendingHeader; header != "" {
		o.pendingHeader = ""
		o.writeHeaderLocked(header)
		return
	}
	o.holding = false
	cards := o.held
	o.held = nil
	for _, card := range cards {
		o.writeCardLocked(card)
	}
}

// firstShow reports whether a warning card is new to this run, so a repeated warning shows once.
func (o *IO) firstShow(card Card) bool {
	return card.Tone != ToneWarning || o.warned.first(card)
}

// shownWarnings are the warning cards already shown, by title and body.
type shownWarnings map[string]bool

// first records card and reports whether it was not shown before.
func (s *shownWarnings) first(card Card) bool {
	key := card.Title + "\x00" + strings.Join(card.Body, "\n")
	if (*s)[key] {
		return false
	}
	if *s == nil {
		*s = shownWarnings{}
	}
	(*s)[key] = true
	return true
}
