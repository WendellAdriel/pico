package ui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// CompactTable renders rows as BaseCommand::renderTable does with Symfony's compact Table: no borders,
// and each cell padded to its column's widest text and followed by one space. Cells are sanitized, since
// the table bypasses the IO's own sanitizing, and keep their formatting tags, which do not count toward
// the width.
func CompactTable(rows [][]string) []string {
	sanitized := make([][]string, len(rows))
	for r, row := range rows {
		sanitized[r] = make([]string, len(row))
		for i, cell := range row {
			sanitized[r][i] = Sanitize(cell)
		}
	}
	rows = sanitized
	var widths []int
	for _, row := range rows {
		for i, cell := range row {
			if i == len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], ansi.StringWidth(Format(cell, false)))
		}
	}
	lines := make([]string, len(rows))
	for r, row := range rows {
		var line strings.Builder
		for i, width := range widths {
			cell := ""
			if i < len(row) {
				cell = row[i]
			}
			line.WriteString(cell)
			line.WriteString(strings.Repeat(" ", width-ansi.StringWidth(Format(cell, false))+1))
		}
		lines[r] = line.String()
	}
	return lines
}
