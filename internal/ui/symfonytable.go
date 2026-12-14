package ui

import (
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// SymfonyTable is Symfony's Table in its default style, for cells of Composer markup. Render returns the
// lines to write, as Table::render writes them to an undecorated output.
type SymfonyTable struct {
	Headers []string
	Rows    [][]string
	// Horizontal puts each header at the start of its row, as setHorizontal does.
	Horizontal bool
	// ColumnWidths and ColumnMaxWidths are setColumnWidth and setColumnMaxWidth, by column index. A cell
	// wider than its maximum wraps.
	ColumnWidths    map[int]int
	ColumnMaxWidths map[int]int
	// StyleGuide draws the symfony-style-guide style SymfonyStyle::table uses: spaces where the default
	// style draws "+" and "|".
	StyleGuide bool
}

// tableRow is a row of cells, or the divider between the header and the body.
type tableRow struct {
	divider bool
	cells   []string
}

// Render draws the table.
func (t SymfonyTable) Render() []string {
	var rows []tableRow
	if t.Horizontal {
		for i, header := range t.Headers {
			cells := []string{header}
			for _, row := range t.Rows {
				cell := ""
				if i < len(row) {
					cell = row[i]
				}
				cells = append(cells, cell)
			}
			rows = append(rows, tableRow{cells: cells})
		}
	} else {
		if len(t.Headers) > 0 {
			rows = append(rows, tableRow{cells: t.Headers})
		}
		rows = append(rows, tableRow{divider: true})
		for _, row := range t.Rows {
			rows = append(rows, tableRow{cells: row})
		}
	}
	columns := 0
	for _, row := range rows {
		columns = max(columns, len(row.cells))
	}
	groups := t.buildRows(rows)
	widths := t.columnWidths(groups, columns)

	crossing, vertical := byte('+'), byte('|')
	if t.StyleGuide {
		crossing, vertical = ' ', ' '
	}
	var lines []string
	separator := func() {
		if columns == 0 {
			return
		}
		var b strings.Builder
		b.WriteByte(crossing)
		for _, width := range widths {
			b.WriteString(strings.Repeat("-", width))
			b.WriteByte(crossing)
		}
		lines = append(lines, b.String())
	}
	renderRow := func(cells []string, format, firstFormat string) {
		var b strings.Builder
		b.WriteByte(vertical)
		for column, width := range widths {
			cell := ""
			if column < len(cells) {
				cell = cells[column]
			}
			content := " " + cell + " "
			if pad := width - plainWidth(content); pad > 0 {
				content += strings.Repeat(" ", pad)
			}
			cellFormat := format
			if column == 0 && firstFormat != "" {
				cellFormat = firstFormat
			}
			b.WriteString(strings.Replace(cellFormat, "%s", content, 1))
			b.WriteByte(vertical)
		}
		lines = append(lines, b.String())
	}

	isHeader, isFirstRow := !t.Horizontal, t.Horizontal
	for _, group := range groups {
		headerSeparator := false
		for _, row := range group {
			if row.divider {
				isHeader, isFirstRow = false, true
				continue
			}
			if len(row.cells) == 0 {
				continue
			}
			if isHeader && !headerSeparator {
				separator()
				headerSeparator = true
			}
			if isFirstRow {
				separator()
				isFirstRow = false
			}
			switch {
			case t.Horizontal:
				renderRow(row.cells, "%s", "<info>%s</info>")
			case isHeader:
				renderRow(row.cells, "<info>%s</info>", "")
			default:
				renderRow(row.cells, "%s", "")
			}
		}
	}
	separator()
	return lines
}

// buildRows is buildTableRows: cells wider than their column's maximum wrap, and every line after a
// cell's first goes to a row of its own in the same group, with the other cells empty.
func (t SymfonyTable) buildRows(rows []tableRow) [][]tableRow {
	groups := make([][]tableRow, len(rows))
	for r, row := range rows {
		if row.divider {
			groups[r] = []tableRow{row}
			continue
		}
		cells := append([]string(nil), row.cells...)
		var extra [][]string
		for column, cell := range cells {
			if limit, ok := t.ColumnMaxWidths[column]; ok && plainWidth(cell) > limit {
				cell = formatAndWrap(cell, limit)
			}
			if !strings.Contains(cell, "\n") {
				cells[column] = cell
				continue
			}
			eol := "\n"
			if strings.Contains(cell, "\r\n") {
				eol = "\r\n"
			}
			for i, line := range strings.Split(cell, eol) {
				line = escapeTrailingBackslash(line)
				if i == 0 {
					cells[column] = line
					continue
				}
				for len(extra) < i {
					extra = append(extra, make([]string, len(cells)))
				}
				extra[i-1][column] = line
			}
		}
		group := []tableRow{{cells: cells}}
		for _, e := range extra {
			group = append(group, tableRow{cells: e})
		}
		groups[r] = group
	}
	return groups
}

// columnWidths is calculateColumnsWidth: each column's widest cell, within its set width and maximum,
// plus the cell padding.
func (t SymfonyTable) columnWidths(groups [][]tableRow, columns int) []int {
	widths := make([]int, columns)
	for column := range columns {
		widest := 0
		for _, group := range groups {
			for _, row := range group {
				if row.divider {
					continue
				}
				width := 0
				if column < len(row.cells) {
					width = plainWidth(row.cells[column])
				}
				width = max(width, t.ColumnWidths[column])
				if limit, ok := t.ColumnMaxWidths[column]; ok {
					width = min(limit, width)
				}
				widest = max(widest, width)
			}
		}
		widths[column] = widest + 2
	}
	return widths
}

// plainWidth is the terminal width of markup once its tags are rendered without colors.
func plainWidth(markup string) int {
	return ansi.StringWidth(Format(markup, false))
}

// escapeTrailingBackslash keeps a line's trailing backslashes from escaping the tag that follows it.
func escapeTrailingBackslash(text string) string {
	if !strings.HasSuffix(text, `\`) {
		return text
	}
	trimmed := strings.ReplaceAll(strings.TrimRight(text, `\`), "\x00", "")
	return trimmed + strings.Repeat("\x00", len(text)-len(trimmed))
}

// formatAndWrap is OutputFormatter::formatAndWrap on an undecorated output: it renders the tags and
// wraps the text at width, cutting words longer than a line.
func formatAndWrap(message string, width int) string {
	var out strings.Builder
	lineLength := 0
	apply := func(text string) {
		out.WriteString(applyWrapped(text, out.String(), width, &lineLength))
	}
	offset := 0
	depth := 0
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
			depth = max(0, depth-1)
			continue
		}
		if _, ok := styleFor(tag); !ok {
			apply(text)
		} else if open {
			depth++
		} else {
			depth = max(0, depth-1)
		}
	}
	apply(message[offset:])
	return strings.NewReplacer("\x00", `\`, `\<`, "<", `\>`, ">").Replace(out.String())
}

var trailingNewline = lazyregexp.New(`\n$`)

// applyWrapped is applyCurrentStyle's wrapping: text continues the current line up to width, then
// wraps on its own.
func applyWrapped(text, current string, width int, lineLength *int) string {
	if text == "" {
		return ""
	}
	if *lineLength == 0 && current != "" {
		text = strings.TrimLeft(text, phpjson.TrimSet)
	}
	prefix := ""
	if *lineLength > 0 {
		i := min(width-*lineLength, len(text))
		prefix = text[:i] + "\n"
		text = text[i:]
	}
	newline := trailingNewline.MatchString(text)
	text = prefix + wordwrapCut(text, width)
	text = strings.TrimRight(text, "\n")
	if newline {
		text += "\n"
	}
	if *lineLength == 0 && current != "" && !strings.HasSuffix(current, "\n") {
		text = "\n" + text
	}
	for line := range strings.SplitSeq(text, "\n") {
		*lineLength += len(line)
		if width <= *lineLength {
			*lineLength = 0
		}
	}
	return text
}

// wordwrapCut is Symfony String's wordwrap(width, "\n", true): PHP's wordwrap over code points.
func wordwrapCut(text string, width int) string {
	if text == "" {
		return ""
	}
	var chars []string
	var mask []byte
	for i, line := range strings.Split(text, "\n") {
		if i > 0 {
			chars = append(chars, "\n")
			mask = append(mask, '#')
		}
		for _, r := range line {
			chars = append(chars, string(r))
			if r == ' ' {
				mask = append(mask, ' ')
			} else {
				mask = append(mask, '?')
			}
		}
	}
	wrapped := phpWordwrapCut(string(mask), width, '#')
	var b strings.Builder
	pos, i, j := -1, -1, 0
	for {
		next := strings.IndexByte(wrapped[pos+1:], '#')
		if next < 0 {
			break
		}
		pos += next + 1
		for i++; i < pos; i++ {
			b.WriteString(chars[j])
			j++
		}
		// A break or space the wrap replaced goes; a cut keeps the next character.
		if j < len(chars) && (chars[j] == "\n" || chars[j] == " ") {
			j++
		}
		b.WriteString("\n")
	}
	for ; j < len(chars); j++ {
		b.WriteString(chars[j])
	}
	return b.String()
}

// phpWordwrapCut is PHP's wordwrap(text, width, string(brk), true) for a one-byte break.
func phpWordwrapCut(text string, width int, brk byte) string {
	var out []byte
	lastStart, lastSpace := 0, 0
	current := 0
	for ; current < len(text); current++ {
		switch {
		case text[current] == brk && current+1 < len(text):
			out = append(out, text[lastStart:current+1]...)
			lastStart, lastSpace = current+1, current+1
		case text[current] == ' ':
			if current-lastStart >= width {
				out = append(out, text[lastStart:current]...)
				out = append(out, brk)
				lastStart = current + 1
			}
			lastSpace = current
		case current-lastStart >= width && lastStart >= lastSpace:
			out = append(out, text[lastStart:current]...)
			out = append(out, brk)
			lastStart, lastSpace = current, current
		case current-lastStart >= width && lastStart < lastSpace:
			out = append(out, text[lastStart:lastSpace]...)
			out = append(out, brk)
			lastStart = lastSpace + 1
			lastSpace = lastStart
		}
	}
	if lastStart != current {
		out = append(out, text[lastStart:current]...)
	}
	return string(out)
}

// Sanitize is ConsoleIO::sanitize: it drops escape sequences and control characters, C1 controls and DEL
// included, keeping newlines. A backslash escaping < or > is never consumed, so escaped markup stays
// escaped. Its pattern needs lookaheads, which RE2 lacks, so this walks the text in the pattern's order.
func Sanitize(text string) string {
	text = validUTF8(text)
	if !needsSanitizing(text) {
		return text
	}
	var out strings.Builder
	out.Grow(len(text))
	for i := 0; i < len(text); {
		c := text[i]
		switch {
		case c == 0x1B:
			i += escapeLength(text, i)
		case c == '\r' && (i+1 == len(text) || text[i+1] != '\n'):
			i++
		case isControl(c):
			i++
		case c == 0xC2 && i+1 < len(text) && text[i+1] >= 0x80 && text[i+1] <= 0x9F:
			i += 2 // U+0080 to U+009F, the C1 controls
		default:
			out.WriteByte(c)
			i++
		}
	}
	return out.String()
}

// validUTF8 is ensureValidUtf8: each ill-formed part becomes a question mark, where a sequence cut short
// counts as one part and any other invalid byte as its own (Unicode's maximal subparts).
func validUTF8(text string) string {
	if utf8.ValidString(text) {
		return text
	}
	var out strings.Builder
	out.Grow(len(text))
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if r != utf8.RuneError || size > 1 {
			out.WriteString(text[i : i+size])
			i += size
			continue
		}
		out.WriteByte('?')
		i += maximalSubpart(text[i:])
	}
	return out.String()
}

// maximalSubpart is the length of the valid start of a UTF-8 sequence that text begins with but does
// not complete, or 1 when its first byte starts no sequence.
func maximalSubpart(text string) int {
	lo, hi, rest := byte(0x80), byte(0xBF), 0
	switch c := text[0]; {
	case c >= 0xC2 && c <= 0xDF:
		rest = 1
	case c == 0xE0:
		lo, rest = 0xA0, 2
	case c == 0xED:
		hi, rest = 0x9F, 2
	case c >= 0xE1 && c <= 0xEF:
		rest = 2
	case c == 0xF0:
		lo, rest = 0x90, 3
	case c == 0xF4:
		hi, rest = 0x8F, 3
	case c >= 0xF1 && c <= 0xF3:
		rest = 3
	}
	n := 1
	for ; n <= rest && n < len(text) && text[n] >= lo && text[n] <= hi; n++ {
		lo, hi = 0x80, 0xBF
	}
	return n
}

// needsSanitizing reports whether text has anything Sanitize drops.
func needsSanitizing(text string) bool {
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c == 0x1B || c == '\r' || isControl(c) || (c == 0xC2 && i+1 < len(text) && text[i+1] >= 0x80 && text[i+1] <= 0x9F) {
			return true
		}
	}
	return false
}

// isControl reports the C0 controls and DEL Sanitize drops: not NUL, newline, carriage return or ESC.
func isControl(c byte) bool {
	return (c >= 0x01 && c <= 0x1F && c != '\n' && c != '\r' && c != 0x1B) || c == 0x7F
}

// escapedMarkup reports a backslash at i that escapes < or >, which no escape sequence consumes.
func escapedMarkup(text string, i int) bool {
	return text[i] == '\\' && i+1 < len(text) && (text[i+1] == '<' || text[i+1] == '>')
}

// escapeLength is the length of the escape sequence at i, which starts with ESC: a CSI sequence, an
// OSC string up to its terminator, or ESC with the character after it, in that order of preference.
func escapeLength(text string, i int) int {
	if i+1 < len(text) && text[i+1] == '[' {
		// CSI: parameters, intermediates, then a final byte, where a backslash escaping markup is none.
		j := i + 2
		for j < len(text) && text[j] >= 0x30 && text[j] <= 0x3F {
			j++
		}
		for j < len(text) && text[j] >= 0x20 && text[j] <= 0x2F {
			j++
		}
		if j < len(text) && text[j] >= 0x40 && text[j] <= 0x7E && !escapedMarkup(text, j) {
			return j + 1 - i
		}
	}
	if i+1 < len(text) && text[i+1] == ']' {
		// OSC: anything but a newline up to BEL or ESC \, where an escaped < or > keeps its backslash.
		for j := i + 2; j < len(text) && text[j] != '\n'; j++ {
			switch {
			case text[j] == 0x07:
				return j + 1 - i
			case text[j] == 0x1B && j+1 < len(text) && text[j+1] == '\\':
				if escapedMarkup(text, j+1) {
					return j + 1 - i
				}
				return j + 2 - i
			}
		}
	}
	// Any other ESC goes with the character after it, unless that is a line break or escapes markup.
	if i+1 == len(text) || text[i+1] == '\r' || text[i+1] == '\n' || escapedMarkup(text, i+1) {
		return 1
	}
	_, size := utf8.DecodeRuneInString(text[i+1:])
	return 1 + size
}
