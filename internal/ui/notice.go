package ui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Notice is a warning or error with two texts: Composer's line, printed when the output is plain, and
// Pico's card, drawn on a color terminal.
type Notice struct {
	Composer string
	Card     Card
}

// Warning is a notice whose card warns under title.
func Warning(composer, title string, body ...string) Notice {
	return Notice{Composer: composer, Card: Card{Tone: ToneWarning, Title: title, Body: body}}
}

// Failure is a notice whose card reports an error under title.
func Failure(composer, title string, body ...string) Notice {
	return Notice{Composer: composer, Card: Card{Tone: ToneError, Title: title, Body: body}}
}

// Note is a notice whose card informs under title.
func Note(composer, title string, body ...string) Notice {
	return Notice{Composer: composer, Card: Card{Tone: ToneNote, Title: title, Body: body}}
}

// WithTry adds steps that help to the notice's card.
func (n Notice) WithTry(steps ...string) Notice {
	n.Card.Try = append(n.Card.Try, steps...)
	return n
}

// Err is the notice as an error: its message is the Composer text, and a color terminal draws its card.
func (n Notice) Err() error {
	return Explain(errors.New(n.Composer), n.Card)
}

// ErrorWriter is what packages write stderr messages to.
type ErrorWriter interface {
	WriteErrorAt(v Verbosity, message string)
}

// Report sends n to w: as a notice when w draws Pico's cards, as Composer's line otherwise.
func Report(w ErrorWriter, v Verbosity, n Notice) {
	if notifier, ok := w.(interface{ Notify(Verbosity, Notice) }); ok {
		notifier.Notify(v, n)
		return
	}
	if w != nil {
		w.WriteErrorAt(v, n.Composer)
	}
}

// Notify reports a notice on stderr at verbosity v. Verbose notices are details, so they take one muted
// line instead of a card.
func (o *IO) Notify(v Verbosity, n Notice) {
	if v > o.Verbosity {
		return
	}
	if o.View != nil {
		o.View.Notice(v, n)
		return
	}
	o.notifyWithoutView(v, n)
}

// notifyWithoutView draws n on stderr directly, as when no view is open or the view has closed.
func (o *IO) notifyWithoutView(v Verbosity, n Notice) {
	if o.hold(v, n.Card) {
		return
	}
	if !o.DrawsCards() {
		o.WriteErrorAt(v, n.Composer)
		return
	}
	if v >= Verbose {
		o.mu.Lock()
		defer o.mu.Unlock()
		o.endStatus()
		o.releaseHeld()
		o.afterCard, o.headerLast = false, false
		write(o.Err, Format(detailLine(n.Card, o.ASCII), true)+"\n")
		return
	}
	o.writeCard(n.Card)
}

// detailLine is a card as one muted line, for verbose output.
func detailLine(card Card, ascii bool) string {
	style := toneStyles[card.Tone]
	icon := style.icon
	if ascii {
		icon = style.asciiIcon
	}
	text := Format(card.Title, false)
	if len(card.Body) > 0 {
		text += ": " + Format(strings.Join(card.Body, " "), false)
	}
	return Indent + "<" + style.title + ">" + icon + "</" + style.title + "> <pico-muted>" + Escape(text) + "</pico-muted>"
}

// DrawsCards reports whether stderr gets Pico's cards: it shows colors and the run is not -vvv, which
// keeps Composer's lines for debugging.
// DrawsReports tells a report, such as validate's or an audit, to print Pico's layout: stdout shows
// colors and the run is neither quiet nor -vvv. Otherwise it prints Composer's lines.
func (o *IO) DrawsReports() bool {
	return o.OutDecorated && o.Verbosity > Quiet && o.Verbosity < Debug
}

func (o *IO) DrawsCards() bool {
	return o.ErrDecorated && o.Verbosity < Debug
}

func (o *IO) writeCard(card Card) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.releaseHeld()
	o.writeCardLocked(card)
}

// writeCardLocked draws a card on stderr, once for a repeated warning. The caller holds o.mu.
func (o *IO) writeCardLocked(card Card) {
	if !o.firstShow(card) {
		return
	}
	o.endStatus()
	lead := "\n"
	if o.afterCard {
		lead = ""
	}
	o.afterCard, o.headerLast = true, false
	write(o.Err, lead+o.Scoped(card).Render(o.Width, o.ASCII, true)+"\n\n")
}

// taggedCard turns a line Composer tags as an error or warning into a card that keeps its text, for
// messages that have no Pico wording.
func taggedCard(message string) (Card, bool) {
	trimmed := strings.TrimSpace(message)
	tone, title := ToneError, "Error"
	switch {
	case strings.HasPrefix(trimmed, "<error>"):
	case strings.HasPrefix(trimmed, "<warning>"):
		tone, title = ToneWarning, "Warning"
	default:
		return Card{}, false
	}
	var body []string
	for line := range strings.SplitSeq(Format(trimmed, false), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			body = append(body, Escape(line))
		}
	}
	return Card{Tone: tone, Title: title, Body: body}, len(body) > 0
}

// mergedWarnings draws several warnings as one card, each under its own title.
func mergedWarnings(cards []Card) Card {
	if len(cards) == 1 {
		return cards[0]
	}
	merged := Card{Tone: ToneWarning, Title: fmt.Sprintf("%d warnings", len(cards))}
	for i, card := range cards {
		if i > 0 {
			merged.Body = append(merged.Body, "")
		}
		merged.Body = append(merged.Body, "<pico-warning>"+card.Title+"</pico-warning>")
		merged.Body = append(merged.Body, card.Body...)
		for _, step := range card.Try {
			if !slices.Contains(merged.Try, step) {
				merged.Try = append(merged.Try, step)
			}
		}
	}
	return merged
}

// Carded is an error that brings its own card.
type Carded interface {
	Card() Card
}

type explained struct {
	error
	card Card
}

func (e explained) Unwrap() error { return e.error }

func (e explained) Card() Card { return e.card }

// Explain attaches Pico's card to err without changing its message, which stays Composer's.
func Explain(err error, card Card) error {
	if err == nil {
		return nil
	}
	return explained{err, card}
}

// CardOf finds the card of err or of an error it wraps.
func CardOf(err error) (Card, bool) {
	var carded Carded
	if errors.As(err, &carded) {
		return carded.Card(), true
	}
	return Card{}, false
}
