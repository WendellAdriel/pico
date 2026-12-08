package cli

import (
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/ui"
)

// reportView draws a report command on a color terminal (decision 0016): the header, framed panels of
// aligned rows, a summary line and cards. Panels share their column widths and frame width, so they line up.
type reportView struct {
	io       *ui.IO
	width    int
	sections []reportSection
	summary  []string
	cards    []ui.Card
}

// reportSection is one panel. Lines, when set, are drawn as they are instead of rows.
type reportSection struct {
	title string
	rows  []reportRow
	lines []string
}

// reportRow is one aligned row. Cells and notes are Pico markup. The last cell is cut to fit the panel;
// each note prints on its own line under the row.
type reportRow struct {
	cells []string
	notes []string
	// wrap wraps the last cell under its column instead of cutting it.
	wrap bool
}

// maxWrappedWidth is the widest a panel grows for rows that wrap, so long text reads in short lines.
const maxWrappedWidth = 80

// minWrappedColumn is the narrowest a wrapping last column gets before it moves under the row.
const minWrappedColumn = 24

// minLastColumn is the narrowest the last column gets before it is left out.
const minLastColumn = 12

// startReport prints the header of a report command and returns its view. The header names the alias
// the user typed, such as why for depends.
func startReport(c *Context, command, detail string) *reportView {
	if c.Command != nil && command == c.Command.Name {
		for _, token := range c.Input.tokens {
			if !strings.HasPrefix(token, "-") {
				if slices.Contains(c.Command.Aliases, token) {
					command = token
				}
				break
			}
		}
	}
	c.IO.WriteHeader(ui.Header("pico", command, detail))
	return &reportView{io: c.IO, width: min(c.App.width-1-len(ui.Indent), maxPanelWidth)}
}

func (r *reportView) section(title string, rows []reportRow) {
	r.sections = append(r.sections, reportSection{title: title, rows: rows})
}

func (r *reportView) textSection(title string, lines []string) {
	r.sections = append(r.sections, reportSection{title: title, lines: lines})
}

// addSummary adds parts to the summary line, which joins them with a muted dot.
func (r *reportView) addSummary(parts ...string) {
	for _, part := range parts {
		if part != "" {
			r.summary = append(r.summary, part)
		}
	}
}

func (r *reportView) card(card ui.Card) {
	r.cards = append(r.cards, card)
}

// flush draws the panels, the summary and the cards on stdout.
func (r *reportView) flush() {
	decorated := r.io.OutDecorated
	format := func(s string) string { return ui.Format(s, decorated) }
	inner := r.width - 4
	widths := r.columnWidths()
	natural := 0
	for _, s := range r.sections {
		natural = max(natural, ansi.StringWidth(format("<pico-heading>"+ui.Escape(s.title)+"</pico-heading>"))+3)
		for _, row := range s.rows {
			width := rowWidth(row, widths)
			if row.wrap {
				width = min(width, maxWrappedWidth)
			}
			natural = max(natural, width)
			for _, note := range row.notes {
				natural = max(natural, ansi.StringWidth(format("  "+note)))
			}
		}
		for _, line := range s.lines {
			natural = max(natural, ansi.StringWidth(format(line)))
		}
	}
	inner = min(inner, natural)
	var out []string
	for _, s := range r.sections {
		var lines []string
		for _, row := range s.rows {
			lines = append(lines, r.rowLines(row, widths, inner)...)
		}
		for _, line := range s.lines {
			lines = append(lines, wrapRenderedLine(format(line), inner)...)
		}
		// A line a wrap could not break, such as a long URL, is cut so the frame keeps to the terminal.
		for i, line := range lines {
			if ansi.StringWidth(line) > inner {
				lines[i] = ansi.Truncate(line, inner, "…")
			}
		}
		title := s.title
		if ansi.StringWidth(title) > inner-3 {
			title = ansi.Truncate(title, max(inner-3, 1), "…")
		}
		out = append(out, "", ui.Panel(title, lines, inner+4, r.io.ASCII, decorated))
	}
	if len(r.summary) > 0 {
		out = append(out, "")
		for _, line := range wrapRenderedLine(format(strings.Join(r.summary, "  <pico-muted>·</pico-muted>  ")), r.width) {
			out = append(out, ui.Indent+line)
		}
	}
	width := r.width + len(ui.Indent)
	for _, card := range r.cards {
		card = r.io.Scoped(card)
		// A card that has to wrap fills the width, as the panels do, instead of ending at its longest line.
		unwrapped, _, _ := strings.Cut(card.Render(1<<16, r.io.ASCII, decorated), "\n")
		card.Wide = card.Wide || ansi.StringWidth(unwrapped) > width
		out = append(out, "", card.Render(width, r.io.ASCII, decorated))
	}
	if len(out) > 0 {
		r.io.WriteBlock(strings.Join(out[1:], "\n"))
	}
}

// columnWidths are the widest rendered cell of each column across every panel.
func (r *reportView) columnWidths() []int {
	var widths []int
	for _, s := range r.sections {
		for _, row := range s.rows {
			for i, cell := range row.cells {
				if i == len(widths) {
					widths = append(widths, 0)
				}
				widths[i] = max(widths[i], ansi.StringWidth(ui.Format(cell, false)))
			}
		}
	}
	return widths
}

// rowWidth is a row's width with every column at its full width.
func rowWidth(row reportRow, widths []int) int {
	width := 0
	for i := range row.cells {
		if i > 0 {
			width += 2
		}
		if i == len(row.cells)-1 {
			width += ansi.StringWidth(ui.Format(row.cells[i], false))
		} else {
			width += widths[i]
		}
	}
	return width
}

// rowLines renders a row and its notes in inner columns. The last cell is cut with "…", or left out
// when fewer than minLastColumn columns are left for it.
func (r *reportView) rowLines(row reportRow, widths []int, inner int) []string {
	decorated := r.io.OutDecorated
	if fixed := fixedWidth(row, widths); len(row.cells) > 1 && fixed > inner {
		return r.stackedLines(row, inner)
	}
	var line strings.Builder
	used := 0
	for i, cell := range row.cells {
		text := ui.Format(cell, decorated)
		last := i == len(row.cells)-1
		if i > 0 {
			if last && row.wrap && inner-used-2 < minWrappedColumn && ansi.StringWidth(text) > inner-used-2 {
				// Too narrow to wrap beside the other cells: the text goes under them.
				var lines []string
				if head := strings.TrimRight(line.String(), " "); head != "" {
					lines = append(lines, head)
				}
				for _, part := range hangingWrap(text, max(inner-4, minLastColumn)) {
					lines = append(lines, "    "+part)
				}
				return append(lines, r.noteLines(row, inner)...)
			}
			if last && inner-used-2 < min(minLastColumn, ansi.StringWidth(text)) {
				break
			}
			line.WriteString("  ")
			used += 2
		}
		if last && row.wrap {
			parts := hangingWrap(text, max(inner-used, minLastColumn))
			line.WriteString(parts[0])
			lines := []string{strings.TrimRight(line.String(), " ")}
			for _, part := range parts[1:] {
				lines = append(lines, strings.Repeat(" ", used)+part)
			}
			return append(lines, r.noteLines(row, inner)...)
		}
		if last {
			line.WriteString(ansi.Truncate(text, inner-used, "…"))
			break
		}
		line.WriteString(text + strings.Repeat(" ", widths[i]-ansi.StringWidth(text)))
		used += widths[i]
	}
	return append([]string{strings.TrimRight(line.String(), " ")}, r.noteLines(row, inner)...)
}

// fixedWidth is the width of a row's cells before the last, with their gaps.
func fixedWidth(row reportRow, widths []int) int {
	width := 0
	for i := range len(row.cells) - 1 {
		width += widths[i] + 2
	}
	return width
}

// stackedLines draw a row whose first cells do not fit the panel: the first cell, wrapped, then the
// others on the lines under it.
func (r *reportView) stackedLines(row reportRow, inner int) []string {
	format := func(s string) string { return ui.Format(s, r.io.OutDecorated) }
	var lines []string
	if first := row.cells[0]; first != "" {
		lines = append(lines, wrapRenderedLine(format(first), inner)...)
	}
	var rest []string
	for _, cell := range row.cells[1:] {
		if cell != "" {
			rest = append(rest, cell)
		}
	}
	if len(rest) > 0 {
		for _, part := range hangingWrap(format(strings.Join(rest, "  ")), max(inner-4, minLastColumn)) {
			lines = append(lines, "    "+part)
		}
	}
	return append(lines, r.noteLines(row, inner)...)
}

// noteLines are a row's notes, indented under it and wrapped to inner columns.
func (r *reportView) noteLines(row reportRow, inner int) []string {
	var lines []string
	for _, note := range row.notes {
		content := strings.TrimLeft(note, " ")
		hang := 2 + len(note) - len(content)
		for _, part := range wrapRenderedLine(ui.Format(content, r.io.OutDecorated), max(inner-hang, minLastColumn)) {
			lines = append(lines, strings.Repeat(" ", hang)+part)
		}
	}
	return lines
}

// hangingWrap wraps a styled line to width columns, a "• " item's later lines indented under its text.
func hangingWrap(text string, width int) []string {
	parts := wrapRenderedLine(text, width)
	if len(parts) < 2 || !strings.HasPrefix(ansi.Strip(text), "• ") {
		return parts
	}
	rest := wrapRenderedLine(strings.Join(parts[1:], " "), max(width-2, minLastColumn))
	for i := range rest {
		rest[i] = "  " + rest[i]
	}
	return append(parts[:1], rest...)
}

// wrapRenderedLine wraps a styled line to width columns.
func wrapRenderedLine(text string, width int) []string {
	if text == "" {
		return []string{""}
	}
	return strings.Split(ansi.Wrap(text, width, ""), "\n")
}

// badge is a short colored label, such as a version change's size.
func badge(style, text string) string {
	return "<" + style + ">" + ui.Escape(text) + "</" + style + ">"
}

// count is "n noun", with an s unless n is one.
func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}
