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
	Body  []string
	Try   []string
}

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
		lines = append(lines, wrapBullet(Format(line, decorated), room)...)
	}
	if len(c.Try) > 0 {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, tag("pico-heading", "Try"))
		for _, step := range c.Try {
			for i, part := range wrapRendered(Format(step, decorated), room-2) {
				prefix := "  "
				if i == 0 {
					prefix = tag(style.border, detail) + " "
				}
				lines = append(lines, prefix+part)
			}
		}
	}
	title := tag(style.title, icon+" "+c.Title)
	return Indent + strings.Join(frame(title, lines, ascii, func(s string) string { return tag(style.border, s) }), "\n"+Indent)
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

// wrapRendered wraps styled text to width columns, keeping each line's styles.
func wrapRendered(text string, width int) []string {
	if text == "" {
		return []string{""}
	}
	return strings.Split(ansi.Wrap(text, width, ""), "\n")
}

// frame draws rendered lines in a rounded border with the rendered title in its top edge. The inside is
// as wide as the widest line or the title; border styles the border characters.
func frame(title string, lines []string, ascii bool, border func(string) string) []string {
	return frameWidth(title, lines, 0, ascii, border)
}

// frameWidth is frame with an inside at least inner columns wide.
func frameWidth(title string, lines []string, inner int, ascii bool, border func(string) string) []string {
	corners := [4]string{"╭", "╮", "╰", "╯"}
	horizontal, vertical := "─", "│"
	if ascii {
		corners, horizontal, vertical = [4]string{"+", "+", "+", "+"}, "-", "|"
	}
	titleWidth := ansi.StringWidth(title)
	inner = max(inner, titleWidth+3)
	for _, line := range lines {
		inner = max(inner, ansi.StringWidth(line))
	}
	out := []string{border(corners[0]+horizontal+" ") + title + border(" "+strings.Repeat(horizontal, inner-titleWidth-1)+corners[1])}
	for _, line := range lines {
		out = append(out, border(vertical)+" "+line+strings.Repeat(" ", inner-ansi.StringWidth(line))+" "+border(vertical))
	}
	return append(out, border(corners[2]+strings.Repeat(horizontal, inner+2)+corners[3]))
}
