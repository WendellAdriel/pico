package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/ui"
)

// A card whose text wraps is as wide as the panels that fill the terminal, instead of ending at its longest
// line; a card that fits keeps its own width.
func TestReportCardsThatWrapFillTheWidth(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
		fill bool
	}{
		{"a wrapping card", "No project uses them. 1 lease is left from a deleted project.", true},
		{"a card that fits", "Nothing to do.", false},
	} {
		var out strings.Builder
		io := &ui.IO{Out: &out, Err: &out, OutDecorated: true, Verbosity: ui.Normal}
		view := &reportView{io: io, width: min(40-1-len(ui.Indent), maxPanelWidth)}
		view.section("Store", []reportRow{{cells: []string{"Packages", "2", "<pico-muted>0 in use · 2 unused, and more text</pico-muted>"}}})
		view.card(ui.Card{Tone: ui.ToneNote, Title: "2 packages are unused", Body: []string{test.body}})
		view.flush()
		// Frames are the bordered blocks: the panel first, the card last.
		var frames [][]int
		for line := range strings.Lines(ansi.Strip(out.String())) {
			switch {
			case strings.Contains(line, "╭"):
				frames = append(frames, []int{ansi.StringWidth(strings.TrimRight(line, "\n"))})
			case strings.ContainsAny(line, "│╰") && len(frames) > 0:
				frames[len(frames)-1] = append(frames[len(frames)-1], ansi.StringWidth(strings.TrimRight(line, "\n")))
			}
		}
		if len(frames) != 2 || slices.Min(frames[0]) != 39 || slices.Max(frames[0]) != 39 ||
			slices.Min(frames[1]) != slices.Max(frames[1]) || (slices.Max(frames[1]) == 39) != test.fill {
			t.Errorf("%s: frame widths %v, want the panel at 39 and the card at 39 only when it wraps\n%s", test.name, frames, ansi.Strip(out.String()))
		}
	}
}
