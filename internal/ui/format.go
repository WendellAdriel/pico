// Package ui renders Pico's terminal output: Composer-style message tags, verbosity, prompts, and progress.
// Commands decide what to say; this package only decides how it looks.
package ui

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
)

// Styles are Composer's message tags. Composer adds highlight and warning to Symfony's four.
// Pico draws them in its own palette, from theme.go.
var styles = map[string]lipgloss.Style{
	"error":     lipgloss.NewStyle().Bold(true).Foreground(red),
	"info":      lipgloss.NewStyle().Foreground(teal),
	"comment":   lipgloss.NewStyle().Foreground(amber),
	"question":  lipgloss.NewStyle().Bold(true).Foreground(accent),
	"highlight": lipgloss.NewStyle().Bold(true).Foreground(accent),
	"warning":   lipgloss.NewStyle().Foreground(amber),
}

var colors = map[string]color.Color{
	"black": lipgloss.Black, "red": lipgloss.Red, "green": lipgloss.Green, "yellow": lipgloss.Yellow,
	"blue": lipgloss.Blue, "magenta": lipgloss.Magenta, "cyan": lipgloss.Cyan, "white": lipgloss.White,
	"gray": lipgloss.BrightBlack, "bright-red": lipgloss.BrightRed, "bright-green": lipgloss.BrightGreen,
	"bright-yellow": lipgloss.BrightYellow, "bright-blue": lipgloss.BrightBlue, "bright-magenta": lipgloss.BrightMagenta,
	"bright-cyan": lipgloss.BrightCyan, "bright-white": lipgloss.BrightWhite,
}

var (
	tagPattern        = lazyregexp.New(`(?i)<(([a-z](?:[^\\<>]*|\\.)*)|/([a-z][^<>]*)?)>`)
	inlineStyle       = lazyregexp.New(`([^=]+)=([^;]+)(;|$)`)
	hexColor          = lazyregexp.New(`^#[0-9a-fA-F]{6}$`)
	unescapeFormatted = strings.NewReplacer("\x00", `\`, `\<`, "<", `\>`, ">")
)

// Format renders Composer-style tags such as <info> or <fg=red;options=bold>, following Symfony's OutputFormatter.
// Undecorated output drops the known tags and keeps any other text that looks like a tag.
func Format(message string, decorated bool) string {
	var out strings.Builder
	var stack []lipgloss.Style
	apply := func(text string) {
		if text == "" {
			return
		}
		if !decorated || len(stack) == 0 {
			out.WriteString(text)
			return
		}
		// Symfony keeps tabs as they are, and the error block's padding counts each one as one column.
		style := stack[len(stack)-1].TabWidth(lipgloss.NoTabConversion)
		for i, line := range strings.Split(text, "\n") {
			if i > 0 {
				out.WriteByte('\n')
			}
			if line != "" {
				out.WriteString(style.Render(line))
			}
		}
	}

	offset := 0
	for _, match := range tagPattern.FindAllStringSubmatchIndex(message, -1) {
		start, end := match[0], match[1]
		if start > 0 && message[start-1] == '\\' {
			continue
		}
		apply(message[offset:start])
		offset = end
		text := message[start:end]
		open := text[1] != '/'
		tag := ""
		switch {
		case open:
			tag = message[match[4]:match[5]]
		case match[6] >= 0:
			tag = message[match[6]:match[7]]
		}
		if !open && tag == "" {
			stack = popStyle(stack)
			continue
		}
		style, ok := styleFor(tag)
		switch {
		case !ok:
			apply(text)
		case open:
			stack = append(stack, style)
		default:
			stack = popStyle(stack)
		}
	}
	apply(message[offset:])
	return unescapeFormatted.Replace(out.String())
}

func popStyle(stack []lipgloss.Style) []lipgloss.Style {
	if len(stack) == 0 {
		return stack
	}
	return stack[:len(stack)-1]
}

func styleFor(tag string) (lipgloss.Style, bool) {
	if style, ok := styles[tag]; ok {
		return style, true
	}
	matches := inlineStyle.FindAllStringSubmatch(tag, -1)
	if len(matches) == 0 {
		return lipgloss.Style{}, false
	}
	style := lipgloss.NewStyle()
	for _, m := range matches {
		key, value := strings.ToLower(m[1]), m[2]
		switch key {
		case "fg", "bg":
			c, ok := namedColor(strings.ToLower(value))
			if !ok {
				return lipgloss.Style{}, false
			}
			if key == "fg" {
				style = style.Foreground(c)
			} else {
				style = style.Background(c)
			}
		case "href":
			style = style.Hyperlink(unescapeFormatted.Replace(value))
		case "options":
			for option := range strings.SplitSeq(strings.ToLower(value), ",") {
				switch option {
				case "bold":
					style = style.Bold(true)
				case "underscore":
					style = style.Underline(true)
				case "blink":
					style = style.Blink(true)
				case "reverse":
					style = style.Reverse(true)
				}
			}
		default:
			return lipgloss.Style{}, false
		}
	}
	return style, true
}

func namedColor(name string) (color.Color, bool) {
	if name == "default" {
		return lipgloss.NoColor{}, true
	}
	if hexColor.MatchString(name) {
		return lipgloss.Color(name), true
	}
	c, ok := colors[name]
	return c, ok
}

// Escape makes text print as is, following Symfony's OutputFormatter::escape.
func Escape(text string) string {
	text = strings.NewReplacer("<", `\<`, ">", `\>`).Replace(text)
	if !strings.HasSuffix(text, `\`) {
		return text
	}
	trimmed := strings.TrimRight(text, `\`)
	return strings.ReplaceAll(trimmed, "\x00", "") + strings.Repeat("\x00", len(text)-len(trimmed))
}

// StripANSI removes terminal escape sequences, for tests and for measuring printed width.
func StripANSI(text string) string {
	return ansi.Strip(text)
}
