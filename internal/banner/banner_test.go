package banner

import (
	"image"
	"image/color"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// decodeSixel reads back the pixels a sixel image paints, as a terminal would.
func decodeSixel(t *testing.T, s string) (map[[2]int]rgb, int) {
	t.Helper()
	body, ok := strings.CutPrefix(s, "\x1bP0;1;0q")
	if !ok || !strings.HasSuffix(body, "\x1b\\") {
		t.Fatalf("not a sixel image: %q", s)
	}
	body = strings.TrimSuffix(body, "\x1b\\")
	palette := map[int]rgb{}
	pixels := map[[2]int]rgb{}
	x, band, current := 0, 0, 0
	number := func(i int) (int, int) {
		j := i
		for j < len(body) && body[j] >= '0' && body[j] <= '9' {
			j++
		}
		n, _ := strconv.Atoi(body[i:j])
		return n, j
	}
	for i := 0; i < len(body); {
		switch c := body[i]; c {
		case '"':
			for i++; i < len(body) && (body[i] >= '0' && body[i] <= '9' || body[i] == ';'); i++ {
			}
		case '#':
			n, j := number(i + 1)
			current, i = n, j
			if i < len(body) && body[i] == ';' {
				var v [4]int
				for k := range v {
					v[k], i = number(i + 1)
				}
				back := func(p int) uint8 { return uint8(min(255, (p*255+50)/100)) } // #nosec G115 -- at most 255.
				palette[n] = rgb{back(v[1]), back(v[2]), back(v[3])}
			}
		case '$':
			x, i = 0, i+1
		case '-':
			x, band, i = 0, band+1, i+1
		default:
			repeat := 1
			if c == '!' {
				repeat, i = number(i + 1)
				c = body[i]
			}
			for range repeat {
				for k := range 6 {
					if (c-63)&(1<<k) != 0 {
						pixels[[2]int{x, band*6 + k}] = palette[current]
					}
				}
				x++
			}
			i++
		}
	}
	return pixels, len(palette)
}

func TestSixelDrawsEveryPixelOverTheBackground(t *testing.T) {
	bg := rgb{10, 10, 18}
	img := image.NewNRGBA(image.Rect(0, 0, 9, 8))
	for x := range 9 {
		img.SetNRGBA(x, 1, color.NRGBA{200, 100, 50, 255})
	}
	img.SetNRGBA(4, 7, color.NRGBA{0, 255, 0, 255}) // in the second band
	img.SetNRGBA(8, 6, color.NRGBA{255, 255, 255, 128})
	pixels, _ := decodeSixel(t, encodeSixel(img, bg))
	near := func(a, b rgb) bool {
		d := func(x, y uint8) int { return abs(int(x) - int(y)) }
		return d(a.r, b.r) <= 2 && d(a.g, b.g) <= 2 && d(a.b, b.b) <= 2
	}
	for y := range 8 {
		for x := range 9 {
			want := bg
			switch {
			case y == 1:
				want = rgb{200, 100, 50}
			case x == 4 && y == 7:
				want = rgb{0, 255, 0}
			case x == 8 && y == 6:
				want = mix(bg, rgb{255, 255, 255}, 128.0/255)
			}
			got, ok := pixels[[2]int{x, y}]
			if !ok || !near(got, want) {
				t.Errorf("pixel %d,%d = %v (drawn %v), want %v", x, y, got, ok, want)
			}
		}
	}
}

// A gradient has more colors than a terminal keeps; they round to 256 at most, and the background stays exact.
func TestSixelKeepsTheBackgroundExactWhenColorsRound(t *testing.T) {
	bg := rgb{10, 10, 18}
	img := image.NewNRGBA(image.Rect(0, 0, 300, 12))
	for x := range 300 {
		for y := range 6 {
			img.SetNRGBA(x, y, color.NRGBA{uint8(x % 256), uint8(x / 2), uint8(255 - x%200), uint8(40 * y)}) // #nosec G115 -- x < 300, y < 6.
		}
	}
	pixels, colors := decodeSixel(t, encodeSixel(img, bg))
	if colors > 256 {
		t.Errorf("%d colors, terminals keep 256", colors)
	}
	for y := range 12 {
		if got := pixels[[2]int{150, y}]; y >= 6 && (abs(int(got.r)-int(bg.r)) > 1 || abs(int(got.b)-int(bg.b)) > 1) {
			t.Errorf("background pixel at row %d = %v, want %v", y, got, bg)
		}
	}
}

func TestKittyChunksAndReplacesItsImage(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 40, 40)) // 6400 bytes, more than one 4096-byte chunk of base64
	s := encodeKitty(img, 7101, 4, 2)
	if !strings.HasPrefix(s, "\x1b_Ga=T,f=32,s=40,v=40,i=7101,p=1,q=2,C=1,c=4,r=2,m=1;") || !strings.Contains(s, "\x1b_Gm=0;") ||
		strings.Count(s, "\x1b\\") != strings.Count(s, "\x1b_G") {
		t.Errorf("kitty sequence %q", s[:min(len(s), 120)])
	}
}

func TestRepliesNameWhatTheTerminalCanDraw(t *testing.T) {
	for _, c := range []struct {
		name, reply string
		want        caps
	}{
		{"kitty", "\x1b_Gi=31;OK\x1b\\\x1b]11;rgb:ffff/ffff/ffff\x1b\\\x1b[6;20;10t\x1b[?62;22;52c",
			caps{kitty: true, background: &rgb{255, 255, 255}, cellW: 10, cellH: 20}},
		{"xterm with sixel", "\x1b]11;rgb:0a0a/0a0a/1212\x07\x1b[?63;1;2;4;6;9;15;22c", caps{sixel: true, background: &rgb{10, 10, 18}}},
		{"Terminal.app", "\x1b]11;rgb:ff/ff/ff\x07\x1b[?1;2c", caps{background: &rgb{255, 255, 255}}},
		{"no answers", "", caps{}},
		{"sixel only as a later parameter", "\x1b[?64;14c", caps{}},
	} {
		got := parseReplies([]byte(c.reply))
		if got.kitty != c.want.kitty || got.sixel != c.want.sixel || got.cellW != c.want.cellW || got.cellH != c.want.cellH ||
			(got.background == nil) != (c.want.background == nil) || (got.background != nil && *got.background != *c.want.background) {
			t.Errorf("%s: %+v (background %v), want %+v (background %v)", c.name, got, got.background, c.want, c.want.background)
		}
	}
}

func TestPickUsesImagesOnlyWhereTheTerminalShowsThem(t *testing.T) {
	env := func(vars map[string]string) func(string) string { return func(k string) string { return vars[k] } }
	for _, c := range []struct {
		name    string
		caps    caps
		queried bool
		vars    map[string]string
		width   int
		want    protocol
		text    bool
	}{
		{"kitty", caps{kitty: true}, true, nil, 100, kittyImages, false},
		{"iTerm2", caps{}, true, map[string]string{"TERM_PROGRAM": "iTerm.app"}, 100, itermImages, false},
		{"sixel with a cell size", caps{sixel: true, cellW: 9, cellH: 19}, true, nil, 100, sixelImages, false},
		{"sixel without a cell size", caps{sixel: true}, true, nil, 100, noImages, true},
		{"tmux", caps{kitty: true}, true, map[string]string{"TMUX": "/tmp/tmux-1/default"}, 100, noImages, true},
		{"no keyboard to ask", caps{}, false, map[string]string{"TERM_PROGRAM": "iTerm.app"}, 100, noImages, true},
		{"Terminal.app", caps{}, true, map[string]string{"TERM_PROGRAM": "Apple_Terminal"}, 100, noImages, true},
		{"too narrow for the image", caps{kitty: true}, true, nil, 48, noImages, true},
		{"too narrow for anything", caps{kitty: true}, true, nil, 44, noImages, false},
	} {
		r := pick(Options{Width: c.width, Getenv: env(c.vars), Version: "0.1.0"}, c.caps, c.queried)
		switch got := r.(type) {
		case *imageRenderer:
			if got.proto != c.want {
				t.Errorf("%s: protocol %v, want %v", c.name, got.proto, c.want)
			}
		case *textRenderer:
			if !c.text {
				t.Errorf("%s: text banner, want protocol %v", c.name, c.want)
			}
		case nil:
			if c.text || c.want != noImages {
				t.Errorf("%s: no banner", c.name)
			}
		}
	}
}

func TestLightBackgroundsGetTheDarkerColors(t *testing.T) {
	r := pick(Options{Width: 100}, caps{background: &rgb{255, 255, 255}}, true).(*textRenderer)
	if r.palette.accent != lightText.accent {
		t.Errorf("light background: accent %d, want %d", r.palette.accent, lightText.accent)
	}
	r = pick(Options{Width: 100}, caps{background: &rgb{30, 30, 30}}, true).(*textRenderer)
	if r.palette.accent != darkText.accent {
		t.Errorf("dark background: accent %d, want %d", r.palette.accent, darkText.accent)
	}
}

// Every line of every frame fits the terminal, and the frames keep one height so redrawing them in place works.
func TestTextFramesFitTheirWidth(t *testing.T) {
	for _, width := range []int{45, 60, 89, 90, 100} {
		l, ok := textLayoutFor(width)
		if !ok {
			t.Fatalf("no layout at %d columns", width)
		}
		height := len(textFrame(0, l, darkText, "v0.1.0", 0, false))
		for i := range 86 {
			lines := textFrame(float64(i)/fps, l, darkText, "v0.1.0", i%20, i%2 == 0)
			if len(lines) != height {
				t.Fatalf("%d columns: frame %d has %d lines, frame 0 %d", width, i, len(lines), height)
			}
			for _, line := range lines {
				if w := ansi.StringWidth(line); w > width {
					t.Fatalf("%d columns: frame %d line is %d wide: %q", width, i, w, ansi.Strip(line))
				}
			}
		}
		last := ansi.Strip(strings.Join(textFrame(endTime, l, darkText, "v0.1.0", 0, false), "\n"))
		for _, want := range []string{"The fast, modern package", "manager for PHP applications.", "v0.1.0  ·  picophp.dev", "▛▀▀▀▜ ▌ ▛▀▀▀▀ ▛▀▀▀▜"} {
			if !strings.Contains(last, want) {
				t.Errorf("%d columns: last frame lacks %q:\n%s", width, want, last)
			}
		}
	}
	if _, ok := textLayoutFor(44); ok {
		t.Error("a banner at 44 columns")
	}
}

// The tagline goes beside the images only when it fits there; the wordmark always fits beside the cube.
func TestImageLayoutFitsItsWidth(t *testing.T) {
	for _, cell := range [][2]int{{9, 19}, {10, 20}, {7, 16}, {16, 32}} {
		for _, width := range []int{60, 80, 100, 120} {
			r := newImageRenderer(sixelImages, width, cell[0], cell[1], darkImage, rgb{}, "v0.1.0")
			if r == nil {
				continue
			}
			if r.textCol+r.wordCols > width || (r.wide && r.textCol+len(Tagline) > width) || (!r.wide && 2+len("manager for PHP applications.") > width) {
				t.Errorf("cell %v at %d columns: cube %d, wordmark %d at %d, wide %v", cell, width, r.cubeCols, r.wordCols, r.textCol, r.wide)
			}
			if got := 2 + r.cubeCols; got > r.textCol {
				t.Errorf("cell %v: the cube (%d columns) runs into the wordmark at %d", cell, got, r.textCol)
			}
		}
	}
}

// The cube settles into the approved final picture: 26 violet cubes and the mint cube lifted out of its corner.
func TestSceneEndsWithTheMintCubeLiftedOut(t *testing.T) {
	end := scene(endTime)
	if len(end) != 27 {
		t.Fatalf("%d cubes at the end, want 27", len(end))
	}
	var lifted placed
	for _, p := range end {
		if p.palette == &mint {
			lifted = p
		}
	}
	if want := (vec3{slot.x + lift.x, slot.y + lift.y, slot.z + lift.z}); lifted.at != want {
		t.Errorf("mint cube at %v, want %v", lifted.at, want)
	}
	if n := len(scene(0)); n != 1 {
		t.Errorf("%d cubes at the start, want the first one", n)
	}
}
