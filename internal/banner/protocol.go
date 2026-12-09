package banner

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"strings"
)

// protocol is how a terminal shows images.
type protocol int

const (
	noImages protocol = iota
	kittyImages
	itermImages
	sixelImages
)

// encodeKitty sends img through the kitty graphics protocol as image id, placed at the cursor across cols
// x rows cells without moving the cursor. Sending the same id again replaces the image.
func encodeKitty(img *image.NRGBA, id, cols, rows int) string {
	data := base64.StdEncoding.EncodeToString(img.Pix)
	var b strings.Builder
	const chunk = 4096
	for i := 0; i < len(data); i += chunk {
		more := 0
		if i+chunk < len(data) {
			more = 1
		}
		if i == 0 {
			fmt.Fprintf(&b, "\x1b_Ga=T,f=32,s=%d,v=%d,i=%d,p=1,q=2,C=1,c=%d,r=%d,m=%d;", img.Rect.Dx(), img.Rect.Dy(), id, cols, rows, more)
		} else {
			fmt.Fprintf(&b, "\x1b_Gm=%d;", more)
		}
		b.WriteString(data[i:min(len(data), i+chunk)])
		b.WriteString("\x1b\\")
	}
	return b.String()
}

// encodeITerm sends img as an inline image in iTerm2's protocol, stretched over cols x rows cells.
func encodeITerm(img *image.NRGBA, cols, rows int) string {
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return fmt.Sprintf("\x1b]1337;File=inline=1;size=%d;width=%d;height=%d;preserveAspectRatio=0:%s\x07",
		buf.Len(), cols, rows, base64.StdEncoding.EncodeToString(buf.Bytes()))
}

// encodeSixel draws img in sixels, blended over bg. A sixel frame cannot erase what an earlier frame drew,
// so every pixel is drawn, the transparent ones in bg, the terminal's background. Terminals keep 256
// colors, so the others are rounded to coarser steps until they fit; bg always stays exact, so the image
// has no visible edge.
func encodeSixel(img *image.NRGBA, bg rgb) string {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	pixels := make([]int, w*h) // palette index
	exact := map[rgb]int{}
	colors := make([]rgb, w*h)
	for i := range pixels {
		p := img.Pix[i*4 : i*4+4]
		c := mix(bg, rgb{p[0], p[1], p[2]}, float64(p[3])/255)
		colors[i] = c
		// Neighbors mostly share a color, so the map only sees where it changes.
		if i == 0 || c != colors[i-1] {
			exact[c] = 0
		}
	}
	quantize := func(c rgb) rgb { return c }
	for step := 2; len(exact) > 256; step *= 2 {
		round := func(v uint8) uint8 { return uint8(min(255, (int(v)+step/2)/step*step)) } // #nosec G115 -- at most 255.
		quantize = func(c rgb) rgb {
			if c == bg {
				return c
			}
			return rgb{round(c.r), round(c.g), round(c.b)}
		}
		exact = map[rgb]int{}
		for _, c := range colors {
			exact[quantize(c)] = 0
		}
	}
	index := map[rgb]int{}
	var palette []rgb
	for i := range pixels {
		if i > 0 && colors[i] == colors[i-1] {
			pixels[i] = pixels[i-1]
			continue
		}
		c := quantize(colors[i])
		n, ok := index[c]
		if !ok {
			n = len(palette)
			index[c] = n
			palette = append(palette, c)
		}
		pixels[i] = n
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\x1bP0;1;0q\"1;1;%d;%d", w, h)
	for n, c := range palette {
		fmt.Fprintf(&b, "#%d;2;%d;%d;%d", n, pct(c.r), pct(c.g), pct(c.b))
	}
	used := make([]bool, len(palette))
	for band := 0; band < h; band += 6 {
		clear(used)
		for y := band; y < min(h, band+6); y++ {
			for x := range w {
				used[pixels[y*w+x]] = true
			}
		}
		var order []int
		for n, u := range used {
			if u {
				order = append(order, n)
			}
		}
		for i, n := range order {
			if i > 0 {
				b.WriteByte('$')
			}
			fmt.Fprintf(&b, "#%d", n)
			run, last := 0, byte(0)
			flush := func() {
				switch {
				case run > 3:
					fmt.Fprintf(&b, "!%d%c", run, last)
				default:
					b.WriteString(strings.Repeat(string(last), run))
				}
			}
			for x := range w {
				bits := 0
				for k := range 6 {
					if y := band + k; y < h && pixels[y*w+x] == n {
						bits |= 1 << k
					}
				}
				ch := byte(63 + bits)
				if run > 0 && ch != last {
					flush()
					run = 0
				}
				last = ch
				run++
			}
			// Trailing empty sixels draw nothing.
			if last != 63 {
				flush()
			}
		}
		b.WriteByte('-')
	}
	b.WriteString("\x1b\\")
	return b.String()
}

// pct is a color channel in sixel's 0 to 100 scale.
func pct(v uint8) int {
	return (int(v)*100 + 127) / 255
}
