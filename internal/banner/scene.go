// Package banner draws Pico's banner: the store cube building layer by layer beside the "pico" wordmark,
// the tagline and the version. Terminals with an image protocol get it drawn as images; the others get
// the text cube in half blocks.
package banner

import (
	"math"
	"sort"
)

// The animation's timeline in seconds. 26 violet cubes drop in one after another, the mint cube drops into
// the last corner and lifts out, then the wordmark sweeps in and the tagline types out.
const (
	dropGap   = 0.03
	fallTime  = 0.22
	mintStart = 26*dropGap + 0.15
	mintEnd   = mintStart + 0.6
	wordStart = mintStart + 0.55
	wordTime  = 0.35
	tagStart  = wordStart + 0.25
	tagTime   = 0.45
	metaStart = wordStart + 0.75
	endTime   = wordStart + 1.3
	fps       = 30
)

// Tagline is the sentence under the wordmark.
const Tagline = "The fast, modern package manager for PHP applications."

// Site is the documentation site the banner names.
const Site = "picophp.dev"

type rgb struct{ r, g, b uint8 }

// The cube's faces, top, left and right.
var (
	violet = [3]rgb{{0xc9, 0xaf, 0xff}, {0x8b, 0x5c, 0xf6}, {0x5b, 0x34, 0xc4}}
	mint   = [3]rgb{{0xa6, 0xf7, 0xe0}, {0x5f, 0xe3, 0xc0}, {0x23, 0xa8, 0x88}}
)

type point struct{ x, y float64 }

type vec3 struct{ x, y, z float64 }

// project is the isometric projection the cube is drawn in.
func project(x, y, z float64) point {
	return point{(x - y) * math.Sqrt(3) / 2, (x+y)*0.5 - z}
}

type face struct {
	corners [4]point
	shade   int
}

// faces are the three faces of the unit cube at c that face the viewer.
func faces(c vec3) [3]face {
	x, y, z := c.x, c.y, c.z
	return [3]face{
		{[4]point{project(x, y, z+1), project(x+1, y, z+1), project(x+1, y+1, z+1), project(x, y+1, z+1)}, 0},
		{[4]point{project(x, y+1, z), project(x+1, y+1, z), project(x+1, y+1, z+1), project(x, y+1, z+1)}, 1},
		{[4]point{project(x+1, y, z), project(x+1, y+1, z), project(x+1, y+1, z+1), project(x+1, y, z+1)}, 2},
	}
}

var (
	slot = vec3{2, 0, 2}
	lift = vec3{0.7, -0.7, 0.95}
	// cubes are the violet cubes in the order they land: bottom layer first, back to front.
	cubes = func() []vec3 {
		var out []vec3
		for x := range 3 {
			for y := range 3 {
				for z := range 3 {
					if c := (vec3{float64(x), float64(y), float64(z)}); c != slot {
						out = append(out, c)
					}
				}
			}
		}
		sort.SliceStable(out, func(i, j int) bool {
			if out[i].z != out[j].z {
				return out[i].z < out[j].z
			}
			return out[i].x+out[i].y < out[j].x+out[j].y
		})
		return out
	}()
	// bounds is the box every frame of the cube fits in, the lifted mint cube included.
	bounds = func() [2]point {
		lo, hi := point{math.Inf(1), math.Inf(1)}, point{math.Inf(-1), math.Inf(-1)}
		for _, c := range append(cubes[:len(cubes):len(cubes)], vec3{slot.x + lift.x, slot.y + lift.y, slot.z + lift.z}) {
			for _, f := range faces(c) {
				for _, p := range f.corners {
					lo = point{min(lo.x, p.x), min(lo.y, p.y)}
					hi = point{max(hi.x, p.x), max(hi.y, p.y)}
				}
			}
		}
		return [2]point{lo, hi}
	}()
)

func ease(t float64) float64 {
	t = max(0, min(1, t))
	return 1 - (1-t)*(1-t)*(1-t)
}

type placed struct {
	at      vec3
	palette *[3]rgb
}

// scene is the cubes on screen at time t, in the order to paint them.
func scene(t float64) []placed {
	var out []placed
	for i, c := range cubes {
		start := float64(i) * dropGap
		if t >= start {
			k := ease((t - start) / fallTime)
			out = append(out, placed{vec3{c.x, c.y, c.z + (1-k)*1.6}, &violet})
		}
	}
	if t >= mintStart {
		k1, k2 := ease((t-mintStart)/0.2), ease((t-mintStart-0.3)/0.3)
		out = append(out, placed{vec3{slot.x + k2*lift.x, slot.y + k2*lift.y, slot.z + (1-k1)*1.6 + k2*lift.z}, &mint})
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].at, out[j].at
		if sa, sb := a.x+a.y+a.z, b.x+b.y+b.z; sa != sb {
			return sa < sb
		}
		return a.z < b.z
	})
	return out
}

// sample is one subsample of the cube: the face that covers it, nil for none, and whether it lies on the
// face's edge, which the image draws as a seam.
type sample struct {
	palette *[3]rgb
	shade   int
	seam    bool
}

// rasterize paints the scene at t into a w x h grid of samples, the cube centered and as large as fits.
// seam is the width of a face's edge band as a fraction of the face, 0 for none.
func rasterize(buf []sample, t float64, w, h int, seam float64) []sample {
	lo, hi := bounds[0], bounds[1]
	scale := min(float64(w)/(hi.x-lo.x), float64(h)/(hi.y-lo.y))
	ox, oy := (float64(w)-(hi.x-lo.x)*scale)/2, (float64(h)-(hi.y-lo.y)*scale)/2
	if cap(buf) < w*h {
		buf = make([]sample, w*h)
	}
	buf = buf[:w*h]
	clear(buf)
	for _, p := range scene(t) {
		for _, f := range faces(p.at) {
			var q [4]point
			for i, c := range f.corners {
				q[i] = point{(c.x-lo.x)*scale + ox, (c.y-lo.y)*scale + oy}
			}
			e1, e2 := point{q[1].x - q[0].x, q[1].y - q[0].y}, point{q[3].x - q[0].x, q[3].y - q[0].y}
			det := e1.x*e2.y - e1.y*e2.x
			minX, maxX := min(q[0].x, q[1].x, q[2].x, q[3].x), max(q[0].x, q[1].x, q[2].x, q[3].x)
			minY, maxY := min(q[0].y, q[1].y, q[2].y, q[3].y), max(q[0].y, q[1].y, q[2].y, q[3].y)
			for sy := max(0, int(minY)); sy < min(h, int(maxY)+1); sy++ {
				for sx := max(0, int(minX)); sx < min(w, int(maxX)+1); sx++ {
					px, py := float64(sx)+0.5-q[0].x, float64(sy)+0.5-q[0].y
					u, v := (px*e2.y-py*e2.x)/det, (e1.x*py-e1.y*px)/det
					if u < 0 || u > 1 || v < 0 || v > 1 {
						continue
					}
					buf[sy*w+sx] = sample{palette: p.palette, shade: f.shade, seam: min(u, 1-u, v, 1-v) < seam}
				}
			}
		}
	}
	return buf
}

// aspect is the cube's width over its height.
func aspect() float64 {
	return (bounds[1].x - bounds[0].x) / (bounds[1].y - bounds[0].y)
}
