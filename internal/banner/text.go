package banner

import (
	"fmt"
	"strings"
)

// textPalette holds the 256-color shades of the text banner, which also works in Terminal.app, whose
// colors stop at 256.
type textPalette struct {
	violet, mint [3]int
	text, muted  int
	accent       int
	gradient     []int
	shine        int
}

var (
	darkText = textPalette{
		violet: [3]int{183, 99, 62}, mint: [3]int{122, 79, 36}, text: 255, muted: 245, accent: 141,
		gradient: []int{141, 141, 147, 153, 117, 116, 122, 79}, shine: 231,
	}
	lightText = textPalette{
		violet: [3]int{141, 98, 55}, mint: [3]int{79, 36, 29}, text: 235, muted: 243, accent: 98,
		gradient: []int{99, 98, 104, 68, 67, 37, 36, 30}, shine: 21,
	}
)

// glyphs spell "pico" in quadrant blocks, five rows each.
var glyphs = map[rune][5]string{
	'p': {"     ", "▛▀▀▀▜", "▌   ▐", "▙▄▄▄▟", "▌    "},
	'i': {"▘", "▌", "▌", "▌", " "},
	'c': {"     ", "▛▀▀▀▀", "▌    ", "▙▄▄▄▄", "     "},
	'o': {"     ", "▛▀▀▀▜", "▌   ▐", "▙▄▄▄▟", "     "},
}

// wordRows are the wordmark's rows, and wordWidth its width in columns.
var wordRows, wordWidth = func() ([5][]rune, int) {
	var rows [5][]rune
	for r := range 5 {
		var parts []string
		for _, ch := range "pico" {
			parts = append(parts, glyphs[ch][r])
		}
		rows[r] = []rune(strings.Join(parts, " "))
	}
	return rows, len(rows[0])
}()

const esc = "\x1b["

// textLayout sizes the text banner for a terminal width: the cube in cells and whether the tagline fits
// beside it. ok is false when the terminal is too narrow for any banner.
type textLayout struct {
	cubeW, cubeH int
	wide         bool
}

// textLayoutFor picks the layout: beside the cube from 90 columns, where the tagline fits, and below it
// down to 45.
func textLayoutFor(width int) (textLayout, bool) {
	switch {
	case width >= 90:
		return textLayout{cubeW: 28, cubeH: 12, wide: true}, true
	case width >= 45:
		return textLayout{cubeW: 18, cubeH: 8}, true
	}
	return textLayout{}, false
}

// cubeCells paints the cube at t in w x h pixels as 256-color indexes, -1 where nothing covers a pixel.
// Each pixel takes its most common face across 4 x 4 subsamples, so faces stay flat.
func cubeCells(t float64, w, h int, p textPalette) [][]int {
	const ss = 4
	buf := rasterize(nil, t, w*ss, h*ss, 0)
	grid := make([][]int, h)
	for y := range h {
		grid[y] = make([]int, w)
		for x := range w {
			votes := map[int]int{}
			hits := 0
			for j := range ss {
				for i := range ss {
					s := buf[(y*ss+j)*w*ss+x*ss+i]
					if s.palette == nil {
						continue
					}
					hits++
					colors := p.violet
					if s.palette == &mint {
						colors = p.mint
					}
					votes[colors[s.shade]]++
				}
			}
			grid[y][x] = -1
			if hits*2 >= ss*ss {
				best := -1
				for color, n := range votes {
					if best < 0 || n > votes[best] || (n == votes[best] && color < best) {
						best = color
					}
				}
				grid[y][x] = best
			}
		}
	}
	return grid
}

// halfBlocks draws pixel rows two at a time with upper and lower half blocks.
func halfBlocks(grid [][]int) []string {
	var lines []string
	for y := 0; y < len(grid); y += 2 {
		var b strings.Builder
		for x := range grid[y] {
			up, down := grid[y][x], -1
			if y+1 < len(grid) {
				down = grid[y+1][x]
			}
			switch {
			case up < 0 && down < 0:
				b.WriteString(esc + "0m ")
			case down < 0:
				fmt.Fprintf(&b, "%s0m%s38;5;%dm▀", esc, esc, up)
			case up < 0:
				fmt.Fprintf(&b, "%s0m%s38;5;%dm▄", esc, esc, down)
			case up == down:
				fmt.Fprintf(&b, "%s0m%s38;5;%dm█", esc, esc, up)
			default:
				fmt.Fprintf(&b, "%s38;5;%d;48;5;%dm▀", esc, up, down)
			}
		}
		lines = append(lines, b.String()+esc+"0m")
	}
	return lines
}

// wordmarkLines draws the wordmark revealed up to reveal (0 to 1), with the light pass at column band.
func wordmarkLines(reveal float64, band int, shining bool, p textPalette) [5]string {
	var out [5]string
	for r, row := range wordRows {
		var b strings.Builder
		for c, ch := range row {
			if ch == ' ' || float64(c) >= reveal*float64(wordWidth) {
				b.WriteByte(' ')
				continue
			}
			color := p.gradient[c*len(p.gradient)/wordWidth]
			if shining && abs(c+r-band) < 2 {
				color = p.shine
			}
			fmt.Fprintf(&b, "%s38;5;%dm%c", esc, color, ch)
		}
		out[r] = b.String() + esc + "0m"
	}
	return out
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// textFrame is the text banner at time t, one string per line. band is the light pass's column when
// shining.
func textFrame(t float64, l textLayout, p textPalette, version string, band int, shining bool) []string {
	cube := halfBlocks(cubeCells(t, l.cubeW, l.cubeH*2, p))
	word := [5]string{}
	if t >= wordStart {
		word = wordmarkLines(ease((t-wordStart)/wordTime), band, shining, p)
	}
	typed := int(float64(len(Tagline)) * ease((t-tagStart)/tagTime))
	meta := ""
	if t > metaStart {
		meta = fmt.Sprintf("%s38;5;%dm%s%s38;5;%dm  ·  %s%s0m", esc, p.accent, version, esc, p.muted, Site, esc)
	}
	right := make([]string, l.cubeH)
	for i := range 5 {
		right[2+i] = word[i]
	}
	gap := "  "
	if l.wide {
		gap = "    "
		right[8] = fmt.Sprintf("%s38;5;%dm%s%s0m", esc, p.text, Tagline[:typed], esc)
		right[10] = meta
	}
	lines := []string{""}
	for r := range l.cubeH {
		lines = append(lines, "  "+cube[r]+gap+right[r])
	}
	if l.wide {
		return append(lines, "")
	}
	first := Tagline[:strings.Index(Tagline, " package")+len(" package")]
	second := Tagline[len(first)+1:]
	return append(lines,
		fmt.Sprintf("  %s38;5;%dm%s%s0m", esc, p.text, first[:min(typed, len(first))], esc),
		fmt.Sprintf("  %s38;5;%dm%s%s0m", esc, p.text, second[:max(0, min(len(second), typed-len(first)-1))], esc),
		"", "  "+meta, "")
}
