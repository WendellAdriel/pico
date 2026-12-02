package ui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Indent is the left margin of everything Pico draws on a terminal.
const Indent = "  "

// Header is the first line of a command's output, as tagged text: the name in a badge whose color
// starts one column into the margin, then the command and a muted detail.
func Header(name, command, detail string) string {
	header := " <pico-title> " + Escape(name) + " </pico-title>"
	if command != "" {
		header += " <pico-heading>" + Escape(command) + "</pico-heading>"
	}
	if detail != "" {
		header += "  <pico-muted>" + Escape(detail) + "</pico-muted>"
	}
	return header
}

// Tone is what a card reports, which sets its icon and color.
type Tone int

const (
	ToneError Tone = iota + 1
	ToneWarning
	ToneNote
	ToneSuccess
)

type toneStyle struct {
	icon, asciiIcon string
	border, title   string
}

var toneStyles = map[Tone]toneStyle{
	ToneError:   {icon: "✗", asciiIcon: "x", border: "pico-danger-border", title: "pico-danger"},
	ToneWarning: {icon: "!", asciiIcon: "!", border: "pico-warning-border", title: "pico-warning"},
	ToneNote:    {icon: "i", asciiIcon: "i", border: "pico-accent", title: "pico-heading"},
	ToneSuccess: {icon: "✓", asciiIcon: "ok", border: "pico-success-border", title: "pico-success"},
}

// Card is a framed message: an error, a warning, a note or a success. Its title and lines may use Pico's
// tags, so dynamic text in them must be escaped. Try lines are commands or steps that help.
type Card struct {
	Tone  Tone
	Title string
	// Body lines are wrapped to fit. A Divider line draws a rule across the card.
	Body []string
	Try  []string
	// Wide makes the card as wide as the terminal allows, so cards drawn together line up.
	Wide bool
}

// Divider is a Body line that separates the lines around it with a rule.
const Divider = "\x00divider"

// Render draws the card at Pico's indent, at most width columns wide (80 when unknown).
func (c Card) Render(width int, ascii, decorated bool) string {
	if width <= 0 {
		width = 80
	}
	style := toneStyles[c.Tone]
	icon, detail := style.icon, "›"
	if ascii {
		icon, detail = style.asciiIcon, ">"
	}
	tag := func(name, text string) string { return Format("<"+name+">"+text+"</"+name+">", decorated) }
	room := max(width-len(Indent)-4, 20)
	var lines []string
	for _, line := range c.Body {
		if line == Divider {
			lines = append(lines, Divider)
			continue
		}
		lines = append(lines, wrapBullet(Format(line, decorated), room)...)
	}
	if len(c.Try) > 0 {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, tag("pico-heading", "Try"))
		for _, step := range c.Try {
			for i, part := range wrapCommand(Format(step, decorated), room-2) {
				prefix := "  "
				if i == 0 {
					prefix = tag(style.border, detail) + " "
				}
				lines = append(lines, prefix+part)
			}
		}
	}
	title := ansi.Truncate(tag(style.title, icon+" "+c.Title), room-3, "…")
	inner := 0
	if c.Wide {
		inner = room
	}
	return Indent + strings.Join(frameWidth(title, lines, inner, ascii, func(s string) string { return tag(style.border, s) }), "\n"+Indent)
}

// wrapBullet wraps a line, and continues a "• " item under its text.
func wrapBullet(text string, width int) []string {
	if !strings.HasPrefix(ansi.Strip(text), "• ") {
		return wrapRendered(text, width)
	}
	parts := wrapRendered(text, width-2)
	for i := 1; i < len(parts); i++ {
		parts[i] = "  " + parts[i]
	}
	return parts
}

// wrapCommand wraps a Try line at its spaces only, so an option such as --no-dev stays whole.
func wrapCommand(text string, width int) []string {
	parts := wrapRendered(strings.ReplaceAll(text, "-", nonBreakingHyphen), width)
	for i, part := range parts {
		parts[i] = strings.ReplaceAll(part, nonBreakingHyphen, "-")
	}
	return parts
}

// nonBreakingHyphen takes a hyphen's place while a line wraps, since ansi.Wrap breaks at every hyphen.
const nonBreakingHyphen = "\u2011"

// wrapRendered wraps styled text to width columns, keeping each line's styles.
func wrapRendered(text string, width int) []string {
	if text == "" {
		return []string{""}
	}
	return strings.Split(ansi.Wrap(text, width, ""), "\n")
}

// frameWidth draws rendered lines in a rounded border with the rendered title in its top edge. The inside
// is at least inner columns wide, and as wide as the widest line or the title; border styles the border.
func frameWidth(title string, lines []string, inner int, ascii bool, border func(string) string) []string {
	corners := [4]string{"╭", "╮", "╰", "╯"}
	horizontal, vertical, tees := "─", "│", [2]string{"├", "┤"}
	if ascii {
		corners, horizontal, vertical, tees = [4]string{"+", "+", "+", "+"}, "-", "|", [2]string{"+", "+"}
	}
	titleWidth := ansi.StringWidth(title)
	inner = max(inner, titleWidth+3)
	for _, line := range lines {
		if line != Divider {
			inner = max(inner, ansi.StringWidth(line))
		}
	}
	out := []string{border(corners[0]+horizontal+" ") + title + border(" "+strings.Repeat(horizontal, inner-titleWidth-1)+corners[1])}
	for _, line := range lines {
		if line == Divider {
			out = append(out, border(tees[0]+strings.Repeat(horizontal, inner+2)+tees[1]))
			continue
		}
		out = append(out, border(vertical)+" "+line+strings.Repeat(" ", inner-ansi.StringWidth(line))+" "+border(vertical))
	}
	return append(out, border(corners[2]+strings.Repeat(horizontal, inner+2)+corners[3]))
}
