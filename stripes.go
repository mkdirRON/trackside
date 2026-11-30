package main

import (
	"bufio"
	"math"
)

// Candy-cane stripes. A line whose agent needs approval is striped in its
// own colour and a light colour, and the stripes crawl along it like a
// turning barber's pole, so a waiting agent shows from across the room. The
// stripes lean at 45°, which is what makes a flat band read as a spiral.
//
// In pixel mode the stripes are a stack of small images laid over the line,
// cut into tiles so no image is much bigger than the line itself, and
// cycled like the ripples. In braille and snapshots they're painted straight
// into the frame.
const (
	stripeFrames = 8   // images per cycle (pixel mode)
	stripeWiden  = 1.5 // a striped line is this much wider than a normal one
	stripeSpeed  = 0.8 // cycles per second
)

// stripePx is one pixel of a striped line.
type stripePx struct {
	x, y int
	s, d float32 // pixels along the line, and across it (signed)
	a    float32 // how much of the pixel the line covers
}

// stripeGeom is every pixel a striped line covers, worked out once per map.
type stripeGeom struct {
	px     []stripePx
	period float64 // pixels along the line for one colour band and one light band
}

// stripePhase is how far the stripes have turned, in cycles. They stand
// still in calm mode.
func stripePhase(sc *Scene) float64 {
	if sc.Calm {
		return 0
	}
	return sc.T * stripeSpeed
}

// stripeLight is the light band's colour: the station white on the light
// map. In braille, light dots would vanish into light land, so there it's
// the alarm colour.
func (r *Renderer) stripeLight() RGB {
	if r.St.InkTrains {
		return r.Th.Alarm
	}
	return r.Th.Stripe
}

// stripes works out (once) which pixels a striped line covers. It keeps
// clear of the line's station circles and terminus bars, which the map has
// already drawn, so they still show through.
func (r *Renderer) stripes(sc *Scene, ln *Line) *stripeGeom {
	if g, ok := r.stripeCache[ln]; ok {
		return g
	}
	k := r.V.K
	pts := r.LinePts(ln)
	hw := k * r.St.Line * stripeWiden / 2
	g := &stripeGeom{period: math.Max(6, 4.4*hw)}
	if r.stripeCache == nil {
		r.stripeCache = map[*Line]*stripeGeom{}
	}
	r.stripeCache[ln] = g
	if len(pts) < 2 {
		return g
	}

	// For each pixel near the line, the nearest point on it: how far along,
	// how far across, and on which side.
	minX, minY, maxX, maxY := pts[0].X, pts[0].Y, pts[0].X, pts[0].Y
	for _, p := range pts {
		minX, minY = math.Min(minX, p.X), math.Min(minY, p.Y)
		maxX, maxY = math.Max(maxX, p.X), math.Max(maxY, p.Y)
	}
	x0, y0 := max(0, int(minX-hw-2)), max(0, int(minY-hw-2))
	x1, y1 := min(r.W-1, int(maxX+hw+2)), min(r.H-1, int(maxY+hw+2))
	if x1 < x0 || y1 < y0 {
		return g
	}
	bw, bh := x1-x0+1, y1-y0+1
	best := make([]float32, bw*bh)
	along := make([]float32, bw*bh)
	across := make([]float32, bw*bh)
	for i := range best {
		best[i] = math.MaxFloat32
	}
	run := 0.0
	for i := 0; i+1 < len(pts); i++ {
		a, b := pts[i], pts[i+1]
		seg := b.Sub(a)
		L := seg.Len()
		if L == 0 {
			continue
		}
		u := seg.Mul(1 / L)
		first, last := i == 0, i+2 == len(pts)
		sx0, sx1 := max(x0, int(math.Min(a.X, b.X)-hw-2)), min(x1, int(math.Max(a.X, b.X)+hw+2))
		sy0, sy1 := max(y0, int(math.Min(a.Y, b.Y)-hw-2)), min(y1, int(math.Max(a.Y, b.Y)+hw+2))
		for y := sy0; y <= sy1; y++ {
			for x := sx0; x <= sx1; x++ {
				p := Pt{float64(x) + 0.5, float64(y) + 0.5}
				rel := p.Sub(a)
				t := rel.Dot(u)
				if (first && t < 0) || (last && t > L) { // square ends
					continue
				}
				t = clamp(t, 0, L)
				dist := float32(rel.Sub(u.Mul(t)).Len())
				j := (y-y0)*bw + (x - x0)
				if dist < best[j] {
					best[j], along[j], across[j] = dist, float32(run+t), float32(u.X*rel.Y-u.Y*rel.X)
				}
			}
		}
		run += L
	}

	// Station circles on this line, and how far each terminus bar reaches.
	type circle struct {
		p Pt
		r float64
	}
	var circles []circle
	for _, s := range sc.Stations {
		if s.Line != nil && !s.Interchange {
			continue // a tick, not a circle
		}
		p := r.V.P(s.P)
		if p.X < minX-20 || p.X > maxX+20 || p.Y < minY-20 || p.Y > maxY+20 {
			continue
		}
		rad, edge := r.St.Station, r.St.StationEdge
		if s.Interchange {
			rad, edge = r.St.Inter, r.St.InterEdge
		}
		circles = append(circles, circle{p, k * (rad + edge/2)})
	}
	bar := k * math.Max(1.6, r.St.Line*0.55) / 2

	for y := y0; y <= y1; y++ {
		for x := x0; x <= x1; x++ {
			j := (y-y0)*bw + (x - x0)
			cov := clamp(hw+0.5-float64(best[j]), 0, 1)
			if cov <= 0 {
				continue
			}
			s := float64(along[j])
			cov *= clamp(s-bar, 0, 1) * clamp(run-s-bar, 0, 1)
			p := Pt{float64(x) + 0.5, float64(y) + 0.5}
			for _, c := range circles {
				cov *= clamp(p.Sub(c.p).Len()-c.r, 0, 1)
			}
			if cov > 0 {
				g.px = append(g.px, stripePx{x, y, along[j], across[j], float32(cov)})
			}
		}
	}
	return g
}

// paintStripes draws stripe pixels into c at phase (in cycles), moved by
// (-ox, -oy). Band edges are softened over about a pixel.
func paintStripes(c *Canvas, px []stripePx, ox, oy int, period, phase float64, col, light RGB) {
	half := period / 2
	for _, p := range px {
		v := float64(p.s+p.d) - phase*period
		g := v - math.Floor(v/period)*period // 0..period
		var in float64                       // how far inside the colour band (negative: inside the light band)
		if g < half {
			in = math.Min(g, half-g)
		} else {
			in = -math.Min(g-half, period-g)
		}
		m := float32(clamp(in/math.Sqrt2+0.5, 0, 1)) // distance across a 45° band edge
		x, y := p.x-ox, p.y-oy
		if x >= 0 && y >= 0 && x < c.W && y < c.H {
			c.put(x, y, light.Mix(col, m), p.a)
		}
	}
}

// stripeTile is one piece of a striped line, for pixel mode.
type stripeTile struct {
	x0, y0, w, h int
	px           []stripePx
}

// tiles cuts a striped line into pieces about `chunk` pixels long, so each
// image is little bigger than the stretch of line in it. Every pixel lands
// in exactly one tile, so tiles never double up where they overlap.
func (g *stripeGeom) tiles(chunk float64, maxTiles int) []stripeTile {
	if len(g.px) == 0 {
		return nil
	}
	longest := float32(0)
	for _, p := range g.px {
		longest = max(longest, p.s)
	}
	chunk = math.Max(chunk, float64(longest)/float64(maxTiles-1))
	byChunk := map[int][]stripePx{}
	n := 0
	for _, p := range g.px {
		i := int(float64(p.s) / chunk)
		byChunk[i] = append(byChunk[i], p)
		n = max(n, i+1)
	}
	var out []stripeTile
	for i := 0; i < n; i++ {
		px := byChunk[i]
		if len(px) == 0 {
			continue
		}
		x0, y0, x1, y1 := px[0].x, px[0].y, px[0].x, px[0].y
		for _, p := range px {
			x0, y0, x1, y1 = min(x0, p.x), min(y0, p.y), max(x1, p.x), max(y1, p.y)
		}
		out = append(out, stripeTile{x0, y0, x1 - x0 + 1, y1 - y0 + 1, px})
	}
	return out
}

// --- Pixel mode: each striped line is a set of tile images per frame.

const maxStripeTiles = 400

func stripeID(line, frame, tile int) int {
	return 10000 + (line*stripeFrames+frame)*maxStripeTiles + tile
}
func stripeSlot(line, tile int) int { return 2000 + line*maxStripeTiles + tile }

type stripeSet struct {
	tiles []stripeTile
	frame int // the frame on screen; -1 when hidden
}

// drawStripes shows the stripes on every line waiting for approval and takes
// them off lines that aren't. A line's images are made the first time it
// needs them and kept until the window, theme or screen changes.
func (a *App) drawStripes(w *bufio.Writer) error {
	held := map[*Line]bool{}
	for _, t := range a.sc.Trains {
		if t.Shown() && t.Held() {
			held[t.Line] = true
		}
	}
	frame := int(stripePhase(a.sc)*stripeFrames) % stripeFrames
	for li, ln := range a.sc.Lines {
		set := a.stripeSets[li]
		if !held[ln] {
			if set != nil && set.frame >= 0 {
				for ti := range set.tiles {
					a.k.hide(w, stripeSlot(li, ti))
				}
				set.frame = -1
			}
			continue
		}
		if set == nil {
			var err error
			if set, err = a.makeStripes(w, li, ln); err != nil {
				return err
			}
		}
		if set.frame != frame { // the stripes moved on: show the next frame's tiles
			for ti, tl := range set.tiles {
				a.k.place(w, stripeSlot(li, ti), stripeID(li, frame, ti), float64(tl.x0), float64(tl.y0), a.cellW, a.cellH, zStripe)
			}
			set.frame = frame
		}
	}
	return nil
}

// makeStripes draws and uploads every frame of one line's stripes.
func (a *App) makeStripes(w *bufio.Writer, li int, ln *Line) (*stripeSet, error) {
	g := a.r.stripes(a.sc, ln)
	set := &stripeSet{tiles: g.tiles(math.Max(48, 3*g.period), maxStripeTiles), frame: -1}
	light := a.r.stripeLight()
	for f := 0; f < stripeFrames; f++ {
		for ti, tl := range set.tiles {
			c := NewCanvas(tl.w, tl.h)
			paintStripes(c, tl.px, tl.x0, tl.y0, g.period, float64(f)/stripeFrames, ln.Color, light)
			c.Tint(a.r.Th.Paper, a.r.Dim)
			buf := make([]byte, c.W*c.H*4)
			c.RGBA8(buf)
			if err := a.k.uploadSmall(w, stripeID(li, f, ti), 32, c.W, c.H, buf); err != nil {
				return nil, err
			}
		}
	}
	if a.stripeSets == nil {
		a.stripeSets = map[int]*stripeSet{}
	}
	a.stripeSets[li] = set
	return set, nil
}
