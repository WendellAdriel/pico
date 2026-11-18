package ui

import (
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// MBStrWidth is PHP's mb_strwidth for UTF-8: East Asian wide and fullwidth characters take two columns,
// every other character, and every invalid byte, takes one.
func MBStrWidth(s string) int {
	width := 0
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		width += runeColumns(r, size)
		s = s[size:]
	}
	return width
}

// MBStrimWidth is mb_strimwidth(s, 0, width, marker): s when it fits in width columns, or else its longest
// prefix that fits with marker appended. Like mbstring, it writes each invalid byte as "?".
func MBStrimWidth(s string, width int, marker string) string {
	room, fits := width, MBStrWidth(s) <= width
	if !fits {
		room -= MBStrWidth(marker)
	}
	var out strings.Builder
	for used := 0; len(s) > 0; {
		r, size := utf8.DecodeRuneInString(s)
		columns := runeColumns(r, size)
		if used+columns > room {
			break
		}
		used += columns
		if r == utf8.RuneError && size <= 1 {
			out.WriteByte('?')
		} else {
			out.WriteString(s[:size])
		}
		s = s[size:]
	}
	if fits {
		return out.String()
	}
	return out.String() + marker
}

// runeColumns reads the wide characters from the terminal width tables, which mark them as two columns.
// mbstring counts the zero-width characters those tables know as one column.
func runeColumns(r rune, size int) int {
	if r == utf8.RuneError && size <= 1 {
		return 1
	}
	if ansi.StringWidth(string(r)) == 2 {
		return 2
	}
	return 1
}
