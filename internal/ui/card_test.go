package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestCardDrawsAnErrorWithWhatToTry(t *testing.T) {
	card := Card{
		Tone:  ToneError,
		Title: "Can't install these packages",
		Body: []string{
			"acme/lib 2.0.0 needs acme/dep ^1.1, but composer.json asks for acme/dep 1.0.0, so no version of acme/lib fits.",
		},
		Try: []string{"pico require acme/lib:^2.0 -W"},
	}
	want := `  ╭─ ✗ Can't install these packages ────────────────────────────────────────╮
  │ acme/lib 2.0.0 needs acme/dep ^1.1, but composer.json asks for acme/dep │
  │ 1.0.0, so no version of acme/lib fits.                                  │
  │                                                                         │
  │ Try                                                                     │
  │ › pico require acme/lib:^2.0 -W                                         │
  ╰─────────────────────────────────────────────────────────────────────────╯`
	if got := ansi.Strip(card.Render(80, false, true)); got != want {
		t.Errorf("card:\n%s\nwant:\n%s", got, want)
	}
}

// Body text and Try lines wrap at spaces only, so an option never splits at its hyphens.
func TestCardKeepsOptionsWhole(t *testing.T) {
	card := Card{Tone: ToneNote, Title: "Preview", Body: []string{"Previews are GitHub pre-releases. Switching keeps you on the preview channel until you run --stable."}}
	got := ansi.Strip(card.Render(100, false, true))
	if !strings.Contains(got, "--stable.") {
		t.Errorf("--stable was split:\n%s", got)
	}
}

func TestCardFitsShortContentAndDrawsEachTone(t *testing.T) {
	for tone, want := range map[Tone]string{
		ToneWarning: "  ╭─ ! Warning ──╮\n  │ Slow mirror. │\n  ╰──────────────╯",
		ToneNote:    "  ╭─ i Note ─────╮\n  │ Slow mirror. │\n  ╰──────────────╯",
	} {
		title := map[Tone]string{ToneWarning: "Warning", ToneNote: "Note"}[tone]
		got := ansi.Strip(Card{Tone: tone, Title: title, Body: []string{"Slow mirror."}}.Render(80, false, true))
		if got != want {
			t.Errorf("%s card:\n%s\nwant:\n%s", title, got, want)
		}
	}
}

func TestCardFallsBackToASCII(t *testing.T) {
	got := Card{Tone: ToneError, Title: "Failed", Body: []string{"No luck."}, Try: []string{"pico install"}}.Render(80, true, false)
	for _, glyph := range []string{"╭", "│", "✗", "›"} {
		if strings.Contains(got, glyph) {
			t.Errorf("ASCII card drew %q:\n%s", glyph, got)
		}
	}
	if !strings.HasPrefix(got, "  +- x Failed -") || !strings.Contains(got, "| > pico install |") {
		t.Errorf("ASCII card:\n%s", got)
	}
}

func TestCardKeepsMarkupOutOfItsWidth(t *testing.T) {
	plain := Card{Tone: ToneNote, Title: "Note", Body: []string{"acme/lib is ready."}}.Render(80, false, true)
	marked := Card{Tone: ToneNote, Title: "Note", Body: []string{"<pico-name>acme/lib</pico-name> is ready."}}.Render(80, false, true)
	if ansi.Strip(plain) != ansi.Strip(marked) {
		t.Errorf("markup changed the layout:\n%s\n%s", ansi.Strip(plain), ansi.Strip(marked))
	}
}

func TestCardTitleIsMarkup(t *testing.T) {
	got := Card{Tone: ToneError, Title: Escape("Can't find <root>"), Try: []string{"pico list"}}.Render(80, false, false)
	want := "  ╭─ ✗ Can't find <root> ──╮\n  │ Try                    │\n  │ › pico list            │\n  ╰────────────────────────╯"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
