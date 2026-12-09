package banner

import (
	"context"
	"fmt"
	"image"
	"io"
	"math"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Options say where the banner draws and how.
type Options struct {
	// In is the keyboard. The banner asks the terminal through it what it can draw, and a key skips the
	// animation. Without a terminal there it draws the text banner without moving.
	In *os.File
	// Out is the terminal the banner draws on, Width its width in columns.
	Out   io.Writer
	Width int
	// Version is Pico's version, shown under the tagline.
	Version string
	// Animate plays the animation when In is a terminal, where a key can skip it; otherwise the banner
	// draws its last frame at once.
	Animate bool
	// Getenv reads TERM_PROGRAM, LC_TERMINAL, TERM and TMUX, which name terminals the queries can't tell.
	Getenv func(string) string
}

// queryWait is how long the terminal has to answer all the queries.
const queryWait = 100 * time.Millisecond

// renderer draws the banner at a time of its animation, from the cursor position saved at its top left.
type renderer interface {
	lines() int
	frame(t float64, band int, shining bool) string
	// shine is the range of columns the light pass crosses at the end, empty for none.
	shine() (from, to int)
}

// Show draws the banner, leaves the cursor at the start of its last line, which is blank, and reports
// whether it drew. It draws nothing when the terminal is too narrow, or too short to hold it, where it
// would scroll its frames apart.
func Show(ctx context.Context, o Options) bool {
	var (
		term *terminal
		c    caps
	)
	if o.In != nil {
		if t, err := openTerminal(o.In); err == nil {
			term = t
			defer term.restore()
			defer term.settle()
			c = term.probe(o.Out, queryWait)
		}
	}
	r := pick(o, c, term != nil)
	if r == nil {
		return false
	}
	n := r.lines()
	if rows := height(o); rows > 0 && n >= rows {
		return false
	}
	// Make room first, so the screen never scrolls under the saved position.
	write(o.Out, "\x1b[?25l"+strings.Repeat("\n", n)+fmt.Sprintf("\x1b[%dA", n)+"\r\x1b7")
	defer write(o.Out, fmt.Sprintf("\x1b8\x1b[%dB\r\x1b[?25h", n-1))
	// Without a keyboard nobody could skip the animation, so it only plays with one.
	if o.Animate && term != nil {
		animate(ctx, o.Out, r, term)
	}
	write(o.Out, r.frame(endTime, 0, false))
	return true
}

// animate plays the frames at 30 per second until the end, a key, or the context's end.
func animate(ctx context.Context, out io.Writer, r renderer, term *terminal) {
	from, to := r.shine()
	last := int(math.Floor(endTime * fps))
	frames := last + 1 + max(0, to-from)
	start := time.Now()
	for i := range frames {
		t, band, shining := float64(i)/fps, 0, false
		if t > endTime {
			t, band, shining = endTime, from+i-last-1, true
		}
		write(out, r.frame(t, band, shining))
		if term.key(time.Until(start.Add(time.Duration(i+1) * time.Second / fps))) {
			return
		}
		if ctx.Err() != nil {
			return
		}
	}
}

// height is the terminal's height in lines, 0 when unknown.
func height(o Options) int {
	for _, f := range []any{o.Out, o.In} {
		if file, ok := f.(*os.File); ok && file != nil {
			if ws, err := unix.IoctlGetWinsize(int(file.Fd()), unix.TIOCGWINSZ); err == nil && ws.Row > 0 { // #nosec G115 -- a file descriptor fits an int.
				return int(ws.Row)
			}
		}
	}
	return 0
}

func write(out io.Writer, s string) {
	_, _ = io.WriteString(out, s)
}

// pick chooses how to draw: images when the terminal answered that it can show them, the text banner
// otherwise, nil when the terminal is too narrow.
func pick(o Options, c caps, queried bool) renderer {
	getenv := o.Getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	version := o.Version
	if version != "" && version[0] >= '0' && version[0] <= '9' {
		version = "v" + version
	}
	palette, imgPalette, bg := darkText, darkImage, rgb{0x0a, 0x0a, 0x12}
	if light(c.background) {
		palette, imgPalette, bg = lightText, lightImage, rgb{0xff, 0xff, 0xff}
	}
	if c.background != nil {
		bg = *c.background
	}
	proto := noImages
	multiplexed := getenv("TMUX") != "" || strings.HasPrefix(getenv("TERM"), "screen") || strings.HasPrefix(getenv("TERM"), "tmux")
	switch {
	case !queried || multiplexed:
	case c.kitty:
		proto = kittyImages
	case getenv("TERM_PROGRAM") == "iTerm.app" || getenv("TERM_PROGRAM") == "WezTerm" || getenv("LC_TERMINAL") == "iTerm2":
		proto = itermImages
	case c.sixel && c.cellW > 0:
		proto = sixelImages
	}
	if proto != noImages {
		cw, ch := c.cellW, c.cellH
		if cw <= 0 || ch <= 0 {
			// kitty and iTerm2 stretch the image over its cells, so a guessed cell size only blurs it.
			cw, ch = 10, 20
		}
		if r := newImageRenderer(proto, o.Width, cw, ch, imgPalette, bg, version); r != nil {
			return r
		}
	}
	l, ok := textLayoutFor(o.Width)
	if !ok {
		return nil
	}
	return &textRenderer{layout: l, palette: palette, version: version}
}

// textRenderer draws the half-block banner, whole lines at a time.
type textRenderer struct {
	layout  textLayout
	palette textPalette
	version string
}

func (r *textRenderer) lines() int {
	return len(textFrame(0, r.layout, r.palette, r.version, 0, false))
}

func (r *textRenderer) frame(t float64, band int, shining bool) string {
	var b strings.Builder
	b.WriteString("\x1b8")
	for i, line := range textFrame(t, r.layout, r.palette, r.version, band, shining) {
		if i > 0 {
			b.WriteString("\r\n")
		}
		b.WriteString("\x1b[2K" + line)
	}
	return b.String()
}

func (r *textRenderer) shine() (int, int) {
	return -3, wordWidth + 8
}

// imageRenderer draws the cube and the wordmark as two images, and the tagline and version as text beside
// them, or under them when the terminal is narrower.
type imageRenderer struct {
	proto              protocol
	cellW, cellH       int
	cubeCols, cubeRows int
	wordCols, wordRows int
	textCol            int
	wide               bool
	palette            imagePalette
	bg                 rgb
	version            string
	lastCube, lastWord float64
	// cubeID and wordID name the images to kitty. They differ from run to run, since a new image under an
	// earlier run's id would replace that banner in the scrollback.
	cubeID, wordID int
	scratch        []sample
}

// newImageRenderer lays the banner out in cells, nil when the wordmark does not fit beside the cube.
func newImageRenderer(proto protocol, width, cellW, cellH int, p imagePalette, bg rgb, version string) *imageRenderer {
	r := &imageRenderer{proto: proto, cellW: cellW, cellH: cellH, cubeRows: 11, wordRows: 5, palette: p, bg: bg, version: version,
		lastCube: -1, lastWord: -1, cubeID: 1000 + os.Getpid()%1000000*2}
	r.wordID = r.cubeID + 1
	r.cubeCols = int(math.Ceil(float64(r.cubeRows*cellH) * 0.96 * aspect() / float64(cellW)))
	r.wordCols = int(math.Ceil(float64(wordmarkWidth(r.wordRows*cellH)) / float64(cellW)))
	r.textCol = 2 + r.cubeCols + 4
	r.wide = r.textCol+len(Tagline) <= width
	if r.textCol+r.wordCols > width {
		return nil
	}
	return r
}

func (r *imageRenderer) lines() int {
	if r.wide {
		return r.cubeRows + 2
	}
	return r.cubeRows + 7
}

func (r *imageRenderer) shine() (int, int) { return 0, 0 }

// at moves to a cell, counted from the banner's top left.
func at(row, col int) string {
	s := "\x1b8"
	if row > 0 {
		s += fmt.Sprintf("\x1b[%dB", row)
	}
	if col > 0 {
		s += fmt.Sprintf("\x1b[%dC", col)
	}
	return s
}

func (r *imageRenderer) image(img *image.NRGBA, id, cols, rows int) string {
	switch r.proto {
	case kittyImages:
		return encodeKitty(img, id, cols, rows)
	case itermImages:
		return encodeITerm(img, cols, rows)
	default:
		return encodeSixel(img, r.bg)
	}
}

func (r *imageRenderer) frame(t float64, _ int, _ bool) string {
	var b strings.Builder
	// The cube moves until the mint cube settles; later frames would draw it the same again.
	cubeT := min(t, mintEnd)
	if cubeT != r.lastCube {
		img := cubeImage(cubeT, r.cubeCols*r.cellW, r.cubeRows*r.cellH, r.palette, &r.scratch)
		b.WriteString(at(1, 2) + r.image(img, r.cubeID, r.cubeCols, r.cubeRows))
		r.lastCube = cubeT
	}
	if reveal := ease((t - wordStart) / wordTime); t >= wordStart && reveal != r.lastWord {
		img := wordmarkImage(reveal, r.wordRows*r.cellH, r.palette)
		padded := image.NewNRGBA(image.Rect(0, 0, r.wordCols*r.cellW, r.wordRows*r.cellH))
		for y := range img.Rect.Dy() {
			copy(padded.Pix[y*padded.Stride:], img.Pix[y*img.Stride:y*img.Stride+img.Rect.Dx()*4])
		}
		b.WriteString(at(2, r.textCol) + r.image(padded, r.wordID, r.wordCols, r.wordRows))
		r.lastWord = reveal
	}
	color := func(c rgb) string { return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", c.r, c.g, c.b) }
	typed := int(float64(len(Tagline)) * ease((t-tagStart)/tagTime))
	meta := ""
	if t > metaStart {
		meta = color(r.palette.accent) + r.version + color(r.palette.muted) + "  ·  " + Site + "\x1b[0m"
	}
	if r.wide {
		b.WriteString(at(8, r.textCol) + color(r.palette.text) + Tagline[:typed] + "\x1b[0m")
		b.WriteString(at(10, r.textCol) + meta)
	} else {
		first := Tagline[:strings.Index(Tagline, " package")+len(" package")]
		second := Tagline[len(first)+1:]
		row := r.cubeRows + 2
		b.WriteString(at(row, 2) + color(r.palette.text) + first[:min(typed, len(first))] + "\x1b[0m")
		b.WriteString(at(row+1, 2) + color(r.palette.text) + second[:max(0, min(len(second), typed-len(first)-1))] + "\x1b[0m")
		b.WriteString(at(row+3, 2) + meta)
	}
	return b.String()
}
