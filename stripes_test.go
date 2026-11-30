package main

import "testing"

func TestStripes(t *testing.T) {
	sc := NewScene()
	th := themes["day"]
	sc.ApplyTheme(th)
	r := NewRenderer(sc, 1000, 600, pixelStyle, th, nil)
	ln := sc.Lines[2] // the Reviewer's line
	g := r.stripes(sc, ln)
	if len(g.px) < 500 {
		t.Fatalf("only %d striped pixels", len(g.px))
	}

	// Interchange circles stay clear, so the map's stations show through.
	for _, s := range sc.Stations {
		if !s.Interchange {
			continue
		}
		c := r.V.P(s.P)
		rad := r.V.K * (r.St.Inter + r.St.InterEdge/2)
		for _, p := range g.px {
			if (Pt{float64(p.x) + 0.5, float64(p.y) + 0.5}).Sub(c).Len() < rad-0.5 && p.a > 0 {
				t.Fatalf("a stripe pixel at (%d,%d) covers a station", p.x, p.y)
			}
		}
	}

	// One full turn brings the stripes back where they started; half a turn
	// swaps the bands.
	paint := func(phase float64) *Canvas {
		c := NewCanvas(r.W, r.H)
		paintStripes(c, g.px, 0, 0, g.period, phase, ln.Color, th.Stripe)
		return c
	}
	a, b, half := paint(0), paint(1), paint(0.5)
	same, differ := true, 0
	for i := range a.Pix {
		if d := a.Pix[i] - b.Pix[i]; d > 1e-3 || d < -1e-3 {
			same = false
		}
		if d := a.Pix[i] - half.Pix[i]; d > 0.2 || d < -0.2 {
			differ++
		}
	}
	if !same {
		t.Error("a full turn of the stripes doesn't match where they started")
	}
	if differ < len(g.px)/2 {
		t.Errorf("half a turn changed only %d values", differ)
	}

	// Tiles share the pixels out: each in exactly one tile, and inside it.
	seen := map[[2]int]int{}
	for _, tl := range g.tiles(48, maxStripeTiles) {
		for _, p := range tl.px {
			if p.x < tl.x0 || p.y < tl.y0 || p.x >= tl.x0+tl.w || p.y >= tl.y0+tl.h {
				t.Fatalf("pixel (%d,%d) is outside its tile", p.x, p.y)
			}
			seen[[2]int{p.x, p.y}]++
		}
	}
	if len(seen) != len(g.px) {
		t.Errorf("tiles hold %d pixels; the line has %d", len(seen), len(g.px))
	}
	for p, n := range seen {
		if n != 1 {
			t.Fatalf("pixel %v is in %d tiles", p, n)
		}
	}
}
