package ui

import (
	"slices"
	"testing"
)

// Tags and escapes do not count toward a column's width, wide characters count twice, and short rows
// are padded with empty cells.
func TestCompactTable(t *testing.T) {
	got := CompactTable([][]string{
		{"<info>ok</info>", `a\<b`, "x"},
		{"日本", "c"},
	})
	want := []string{
		"<info>ok</info>   a\\<b x ",
		"日本 c     ",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}
