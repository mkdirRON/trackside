package main

import "bufio"

// Lit lines. The map draws every agent's line pale; while an agent works,
// its line is lit: a full-colour copy (glow, track, ticks, terminus bars and
// the stations on it) laid over the pale one. It fades in and out with the
// train's lights, so starting and stopping work never redraws the map.

// litLine is a lit line in a canvas just big enough to hold it, whose
// top-left corner sits at (x0, y0) on the map.
type litLine struct {
	c      *Canvas
	x0, y0 int
}

// drawLit draws line i as it looks while its agent works, in colour col.
func (r *Renderer) drawLit(sc *Scene, i int, col RGB) *litLine {
	ln := sc.Lines[i]
	k, st := r.V.K, r.St
	pts := r.LinePts(ln)
	if ln.Ext != nil {
		pts = append(pts, r.V.Ps(ln.Ext.Pts)...)
	}
	margin := k*(st.Inter+st.InterEdge+st.TickLen+st.Line+st.GlowW+3*st.GlowBlur) + 4
	x0, y0, x1, y1 := r.W, r.H, 0, 0
	for _, p := range pts {
		x0, y0 = min(x0, int(p.X-margin)), min(y0, int(p.Y-margin))
		x1, y1 = max(x1, int(p.X+margin)+1), max(y1, int(p.Y+margin)+1)
	}
	x0, y0, x1, y1 = max(0, x0), max(0, y0), min(r.W, x1), min(r.H, y1)
	if x1 <= x0 || y1 <= y0 {
		return &litLine{c: NewCanvas(1, 1)}
	}
	l := &litLine{c: NewCanvas(x1-x0, y1-y0), x0: x0, y0: y0}
	off := Pt{float64(x0), float64(y0)}
	c := l.c
	if st.GlowW > 0 && r.Th.Glow > 0 { // a soft glow, drawn first so the line sits on it
		c.Stroke(shifted(r.LinePts(ln), off), k*st.GlowW, col, 1, Dash{})
		c.Blur(max(1, int(k*st.GlowBlur)), 3)
		c.Fade(r.Th.Glow)
	}
	r.drawLine(c, ln, "lit", col, off)
	for _, s := range sc.Stations {
		if s.Line == ln && !s.Interchange {
			r.drawTick(c, s, col, off)
		}
	}
	for _, s := range sc.Stations { // its station circles go back on top
		if s.Line != nil && !s.Interchange {
			continue
		}
		if _, d := ln.Path.Project(s.P); d < 3 {
			r.drawCircle(c, s, true, off)
		}
	}
	return l
}

// lit is line i lit, kept for drawing frames in braille and snapshots.
func (r *Renderer) lit(sc *Scene, i int) *litLine {
	ln := sc.Lines[i]
	if l, ok := r.litCache[ln]; ok {
		return l
	}
	if r.litCache == nil {
		r.litCache = map[*Line]*litLine{}
	}
	l := r.drawLit(sc, i, ln.Color)
	r.litCache[ln] = l
	return l
}

// litLevel is how brightly train t's line is lit: 0 (pale) to
// fillLevels-1 (full colour), following its lights.
func litLevel(t *Train) int {
	if !t.Shown() {
		return 0
	}
	return fillLevel(t.Fill)
}

// --- Pixel mode: each lit line is a grid of tiles, one set per light level.

const (
	litTile     = 64  // pixels
	maxLitTiles = 600 // per line
)

func litID(line, level, tile int) int {
	return 40000 + (line*(fillLevels-1)+level-1)*maxLitTiles + tile
}
func litSlot(line, tile int) int { return 6000 + line*maxLitTiles + tile }

type litSet struct {
	tiles  []box // in the lit canvas's own pixels
	x0, y0 int
	level  int // the level on screen; 0 when hidden
}

// drawLitLines lights the lines of working agents and dims the rest. A
// line's images are made in the background the first time it lights up
// (see startLit) and kept until the window, theme or screen changes; until
// they're ready the line stays pale.
func (a *App) drawLitLines(w *bufio.Writer) error {
	for i, t := range a.sc.Trains {
		level := litLevel(t)
		set := a.litSets[i]
		if level == 0 {
			if set != nil && set.level > 0 {
				for ti := range set.tiles {
					a.k.hide(w, litSlot(i, ti))
				}
				set.level = 0
			}
			continue
		}
		if set == nil {
			a.startLit(i)
			continue
		}
		if set.level != level {
			for ti, b := range set.tiles {
				a.k.place(w, litSlot(i, ti), litID(i, level, ti), float64(set.x0+b.x0), float64(set.y0+b.y0), a.cellW, a.cellH, zLit)
			}
			set.level = level
		}
	}
	return nil
}

// litImages is a lit line ready to upload: its tiles, and each tile's
// picture (straight RGBA) at every light level.
type litImages struct {
	gen, line int
	set       *litSet
	w, h      []int      // by tile
	rgba      [][][]byte // by level-1, then tile
}

// startLit draws line i lit in the background. Drawing a long diagonal line
// with its glow takes a tenth of a second or so at retina size: too long
// to keep the frame loop waiting.
func (a *App) startLit(i int) {
	if a.litPending[i] {
		return
	}
	if a.litPending == nil {
		a.litPending = map[int]bool{}
	}
	a.litPending[i] = true
	gen, r, sc, col, dim := a.litGen, a.r, a.sc, a.sc.Lines[i].Color, a.r.Dim // dim by value: layout may change r.Dim meanwhile
	go func() { a.litReady <- makeLitImages(r, sc, i, col, dim, gen) }()
}

// gotLit uploads a lit line made in the background, unless the screen has
// been laid out again since it was started.
func (a *App) gotLit(w *bufio.Writer, li litImages) error {
	if li.gen != a.litGen {
		return nil
	}
	delete(a.litPending, li.line)
	for lv := range li.rgba {
		for ti, buf := range li.rgba[lv] {
			if err := a.k.uploadSmall(w, litID(li.line, lv+1, ti), 32, li.w[ti], li.h[ti], buf); err != nil {
				return err
			}
		}
	}
	if a.litSets == nil {
		a.litSets = map[int]*litSet{}
	}
	a.litSets[li.line] = li.set
	return nil
}

// makeLitImages draws line i lit, cuts it into tiles (skipping empty ones)
// and makes each tile's picture at every light level. It only reads r and
// the scene's fixed geometry, so it can run beside the frame loop.
func makeLitImages(r *Renderer, sc *Scene, i int, col RGB, dim float32, gen int) litImages {
	l := r.drawLit(sc, i, col)
	c := l.c
	var tiles []box
	for size := litTile; ; size *= 2 {
		tiles = tiles[:0]
		for ty := 0; ty < c.H; ty += size {
			for tx := 0; tx < c.W; tx += size {
				b := box{tx, ty, min(tx+size, c.W), min(ty+size, c.H)}
				if c.anyIn(b) {
					tiles = append(tiles, b)
				}
			}
		}
		if len(tiles) <= maxLitTiles {
			break
		}
	}
	li := litImages{gen: gen, line: i, set: &litSet{tiles: tiles, x0: l.x0, y0: l.y0}}
	for _, b := range tiles {
		li.w, li.h = append(li.w, b.x1-b.x0), append(li.h, b.y1-b.y0)
	}
	for lv := 1; lv < fillLevels; lv++ {
		alpha := float32(lv) / (fillLevels - 1)
		var level [][]byte
		for _, b := range tiles {
			t := c.crop(b, alpha)
			t.Tint(r.Th.Paper, dim)
			buf := make([]byte, t.W*t.H*4)
			t.RGBA8(buf)
			level = append(level, buf)
		}
		li.rgba = append(li.rgba, level)
	}
	return li
}

// anyIn reports whether anything is drawn inside b (x1, y1 exclusive).
func (c *Canvas) anyIn(b box) bool {
	for y := b.y0; y < b.y1; y++ {
		for x := b.x0; x < b.x1; x++ {
			if c.Pix[(y*c.W+x)*4+3] > 0.002 {
				return true
			}
		}
	}
	return false
}

// crop copies region b (x1, y1 exclusive) into a new canvas, faded by alpha.
func (c *Canvas) crop(b box, alpha float32) *Canvas {
	out := NewCanvas(b.x1-b.x0, b.y1-b.y0)
	for y := b.y0; y < b.y1; y++ {
		src := c.Pix[(y*c.W+b.x0)*4 : (y*c.W+b.x1)*4]
		dst := out.Pix[(y-b.y0)*out.W*4 : (y-b.y0+1)*out.W*4]
		for i, v := range src {
			dst[i] = v * alpha
		}
	}
	return out
}
