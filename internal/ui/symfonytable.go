package ui

import (
	"strings"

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

var unsafeControls = lazyregexp.New("\x1B\\[[\x30-\x3F]*[\x20-\x2F]*[\x40-\x7E]|\x1B\\].*?(?:\x1B\\\\|\x07)|\x1B.|[\x01-\x09\x0B\x0C\x0E-\x1A]|\r(?:[^\n]|$)")

// Sanitize is ConsoleIO::sanitize: it drops escape sequences and control characters, keeping newlines.
func Sanitize(text string) string {
	text = strings.ToValidUTF8(text, "?")
	if !strings.ContainsAny(text, "\x1B\x01\x02\x03\x04\x05\x06\x07\x08\x09\x0B\x0C\x0E\x0F\x10\x11\x12\x13\x14\x15\x16\x17\x18\x19\x1A\r") {
		return text
	}
	return unsafeControls.ReplaceAllStringFunc(text, func(match string) string {
		// A lone carriage return goes, but the character after it stays.
		if match[0] == '\r' && len(match) > 1 {
			return match[1:]
		}
		return ""
	})
}
