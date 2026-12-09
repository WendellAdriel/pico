package banner

import (
	"bytes"
	_ "embed"
	"image"
	"image/color"
	"image/png"
	"math"
	"sync"
)

// wordmarkPNG is "pico" set in JetBrains Mono (SIL Open Font License 1.1), as a grayscale coverage mask.
//
//go:embed wordmark.png
var wordmarkPNG []byte

// mask is the wordmark's coverage, 0 to 1, and xHeight the rows of its "o", where the cursor sits.
type mask struct {
	w, h     int
	cover    []float64
	xTop, xH int
}

var loadMask = sync.OnceValue(func() *mask {
	img, err := png.Decode(bytes.NewReader(wordmarkPNG))
	if err != nil {
		panic("banner: embedded wordmark: " + err.Error())
	}
	b := img.Bounds()
	m := &mask{w: b.Dx(), h: b.Dy(), cover: make([]float64, b.Dx()*b.Dy())}
	top, bottom := m.h, 0
	for y := range m.h {
		for x := range m.w {
			g := color.GrayModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.Gray)
			m.cover[y*m.w+x] = float64(g.Y) / 255
			// The last quarter holds only the "o", which spans the x-height.
			if x >= m.w*3/4 && g.Y > 127 {
				top, bottom = min(top, y), max(bottom, y)
			}
		}
	}
	m.xTop, m.xH = top, bottom-top+1
	return m
})

// imagePalette holds the true colors of the image banner and the text beside it.
type imagePalette struct {
	from, to, cursor    rgb
	text, muted, accent rgb
	seam                [2]rgb // mixed into violet and mint faces for their edges
}

var (
	darkImage = imagePalette{
		from: rgb{0xb4, 0x9b, 0xf9}, to: rgb{0x5f, 0xe3, 0xc0}, cursor: rgb{0x5f, 0xe3, 0xc0},
		text: rgb{230, 227, 240}, muted: rgb{138, 134, 153}, accent: rgb{177, 140, 255},
		seam: [2]rgb{{0x1a, 0x0f, 0x45}, {0x06, 0x3a, 0x30}},
	}
	lightImage = imagePalette{
		from: rgb{0x6d, 0x3f, 0xd8}, to: rgb{0x12, 0x84, 0x6a}, cursor: rgb{0x12, 0x84, 0x6a},
		text: rgb{26, 26, 26}, muted: rgb{110, 106, 120}, accent: rgb{109, 63, 216},
		seam: [2]rgb{{0x1a, 0x0f, 0x45}, {0x06, 0x3a, 0x30}},
	}
)

func mix(a, b rgb, k float64) rgb {
	f := func(x, y uint8) uint8 { return uint8(math.Round(float64(x) + (float64(y)-float64(x))*k)) }
	return rgb{f(a.r, b.r), f(a.g, b.g), f(a.b, b.b)}
}

// cubeImage draws the cube at t in a w x h image with smoothed edges and a darker seam around each face.
// scratch holds the samples between frames, so an animation allocates them once.
func cubeImage(t float64, w, h int, p imagePalette, scratch *[]sample) *image.NRGBA {
	// Each sample costs time, so a large image, from a terminal with large cells, takes fewer per pixel;
	// its pixels are small enough that the edges stay smooth.
	ss := 3
	if w*h > 80000 {
		ss = 2
	}
	*scratch = rasterize(*scratch, t, w*ss, h*ss, 0.06)
	buf := *scratch
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			var r, g, b, n float64
			for j := range ss {
				for i := range ss {
					s := buf[(y*ss+j)*w*ss+x*ss+i]
					if s.palette == nil {
						continue
					}
					c := s.palette[s.shade]
					if s.seam {
						seam := p.seam[0]
						if s.palette == &mint {
							seam = p.seam[1]
						}
						c = mix(c, seam, 0.55)
					}
					r, g, b, n = r+float64(c.r), g+float64(c.g), b+float64(c.b), n+1
				}
			}
			if n > 0 {
				img.SetNRGBA(x, y, color.NRGBA{uint8(r / n), uint8(g / n), uint8(b / n), uint8(math.Round(255 * n / float64(ss*ss)))})
			}
		}
	}
	return img
}

// wordmarkImage draws the wordmark in an h pixels tall image, in a left-to-right gradient, revealed up to
// reveal (0 to 1), with a block cursor after it once it is whole. width is the image's width for this
// height.
func wordmarkImage(reveal float64, h int, p imagePalette) *image.NRGBA {
	m := loadMask()
	glyphH := int(math.Round(float64(h) * 0.8))
	scale := float64(glyphH) / float64(m.h)
	glyphW := int(math.Round(float64(m.w) * scale))
	top := (h - glyphH) / 2
	cursorH := float64(m.xH) * scale
	cursorX, cursorW := glyphW+int(math.Round(cursorH*0.32)), int(math.Round(cursorH*0.47))
	img := image.NewNRGBA(image.Rect(0, 0, wordmarkWidth(h), h))
	shown := int(reveal * float64(glyphW))
	for y := range glyphH {
		for x := range min(shown, glyphW) {
			// The average coverage of the source pixels this pixel covers.
			x0, x1 := int(float64(x)/scale), max(int(float64(x)/scale)+1, int(float64(x+1)/scale))
			y0, y1 := int(float64(y)/scale), max(int(float64(y)/scale)+1, int(float64(y+1)/scale))
			var sum float64
			for sy := y0; sy < min(y1, m.h); sy++ {
				for sx := x0; sx < min(x1, m.w); sx++ {
					sum += m.cover[sy*m.w+sx]
				}
			}
			a := sum / float64((min(y1, m.h)-y0)*(min(x1, m.w)-x0))
			if a > 0 {
				c := mix(p.from, p.to, float64(x)/float64(glyphW))
				img.SetNRGBA(x, top+y, color.NRGBA{c.r, c.g, c.b, uint8(math.Round(a * 255))})
			}
		}
	}
	if reveal >= 1 {
		cy := top + int(math.Round(float64(m.xTop)*scale))
		for y := cy; y < cy+int(math.Round(cursorH)); y++ {
			for x := cursorX; x < cursorX+cursorW; x++ {
				img.SetNRGBA(x, y, color.NRGBA{p.cursor.r, p.cursor.g, p.cursor.b, 255})
			}
		}
	}
	return img
}

// wordmarkWidth is the width of the wordmark image h pixels tall, cursor included.
func wordmarkWidth(h int) int {
	m := loadMask()
	scale := math.Round(float64(h)*0.8) / float64(m.h)
	cursorH := float64(m.xH) * scale
	return int(math.Round(float64(m.w)*scale)) + int(math.Round(cursorH*0.32)) + int(math.Round(cursorH*0.47)) + 1
}
