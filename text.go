package main

import (
	"bufio"
	"fmt"
	"math"
)

// Map text in pixel mode, set in Menlo (see font.go):
// each line's marker (its route bullet, then its name) and the status
// box under the map. Each is one small image, drawn and sent again only when
// what it says changes.

// letterEm is a bullet letter's font size, as a fraction of the bullet's
// width. Other map text is one letter per terminal cell (textSize).
const letterEm = 0.66

// sprite is a piece of text drawn as an image.
type sprite struct {
	slot, id int
	sig      string  // what it shows: a change means draw and send it again
	x, y     float64 // top-left corner, in window pixels
	z        int
	draw     func() *Canvas
}

// textSprites is the text to show on the current screen: every line's marker,
// and on the map the status box.
func (a *App) textSprites(th Theme) []sprite {
	var out []sprite
	for _, m := range a.markers() {
		out = append(out, a.markerSprite(m, th))
	}
	if a.screen == screenMap {
		out = append(out, a.boxSprite(th))
	}
	return out
}

// drawText shows the text sprites, sending any that changed, and takes away
// any that are no longer wanted.
func (a *App) drawText(w *bufio.Writer, th Theme) error {
	shown := map[int]bool{}
	for _, s := range a.textSprites(th) {
		if a.textSig[s.slot] != s.sig {
			// New words: send them under the slot's other id, so the old
			// picture stays up until the new one replaces it (no blink).
			if a.textAlt == nil {
				a.textAlt = map[int]bool{}
			}
			a.textAlt[s.slot] = !a.textAlt[s.slot]
			c := s.draw()
			buf := make([]byte, c.W*c.H*4)
			c.RGBA8(buf)
			if err := a.k.uploadSmall(w, a.textID(s), 32, c.W, c.H, buf); err != nil {
				return err
			}
			a.textSig[s.slot] = s.sig
		}
		a.k.place(w, s.slot, a.textID(s), s.x, s.y, a.cellW, a.cellH, s.z)
		shown[s.slot] = true
	}
	for slot := range a.textSig {
		if !shown[slot] {
			a.k.hide(w, slot)
		}
	}
	return nil
}

// textID is the image id a text sprite is shown under right now: its own,
// or its second (far above every other id Trackside uses).
func (a *App) textID(s sprite) int {
	if a.textAlt[s.slot] {
		return s.id + 100000
	}
	return s.id
}

// textSize is the font size for map text: one letter per terminal cell.
func (a *App) textSize() float64 { return a.ty.EmForCell(a.cellW) }

// haloWidth is how far a label's halo reaches past its letters, in pixels.
func (a *App) haloWidth() float64 { return math.Max(2, a.cellW*0.18) }

// tagCellOffset is how many cells from the left edge of a marker's letter
// cell its name starts: clear of the bullet and its halo, on a cell boundary
// so the name lines up with the terminal's own text.
func (a *App) tagCellOffset() int {
	d := float64(a.markerSize())
	return 1 + int(math.Ceil((d/2+a.haloWidth()+0.3*a.cellW)/a.cellW-0.5))
}

// tagRun is a line's name beside its bullet: in the line's colour, slanted,
// with a halo of the land's colour so it reads as printed into the map.
func (a *App) tagRun(tag string, col RGB, th Theme) textRun {
	return textRun{text: tag, size: a.textSize(), col: col, italic: true, halo: a.haloWidth(), haloCol: th.Paper}
}

// markerCells is how many cells a marker covers, from its letter's cell to
// the end of its name. Layout works in cells, so it's rounded up.
func (a *App) markerCells(tag string) int {
	if a.ty == nil {
		return 3 + len([]rune(tag)) // letter, two spaces, tag
	}
	t := a.tagRun(tag, RGB{}, Theme{})
	return a.tagCellOffset() + int(math.Ceil((a.ty.Width(t)+a.haloWidth())/a.cellW))
}

// markerSprite is a line's marker, drawn like a route bullet on a subway
// map: a solid disc in the line's colour with its letter knocked out of it,
// then the line's name in its colour. A halo of the land's colour around
// both clears the streets behind them.
func (a *App) markerSprite(m marker, th Theme) sprite {
	ln := a.sc.Lines[m.line]
	d := float64(a.markerSize())
	hw := a.haloWidth()
	letter := textRun{text: ln.Code, size: d * letterEm, col: th.Paper, bold: true}
	tag := a.tagRun(m.tag, ln.Color, th)
	cx, cy := (float64(m.col)-0.5)*a.cellW, (float64(m.row)-0.5)*a.cellH
	x0, y0 := cx-d/2-hw-1, cy-d/2-hw-1 // the sprite's corner on the window
	tagX := (float64(m.col-1+a.tagCellOffset()))*a.cellW - x0
	w := int(math.Ceil(tagX + a.ty.Width(tag) + 2*hw + 2))
	h := int(math.Ceil(d + 2*hw + 2))
	dim := a.r.Dim
	return sprite{
		slot: markerSlot + m.line, id: markerID + m.line, z: zMarker,
		sig: fmt.Sprint(ln.Code, m.tag, ln.Color, th.Paper, dim, w, h, tagX),
		x:   x0, y: y0,
		draw: func() *Canvas {
			c := NewCanvas(w, h)
			mx, my := cx-x0, cy-y0
			c.Disc(mx, my, d/2+hw, th.Paper, 1) // halo
			c.Disc(mx, my, d/2, ln.Color, 1)
			a.ty.Draw(c, mx-a.ty.Width(letter)/2, my+a.ty.CapHeight(letter.size)/2, letter, 1)
			a.ty.Draw(c, tagX, my+a.ty.CapHeight(tag.size)/2, tag, 1)
			c.Tint(th.Paper, dim)
			return c
		},
	}
}

// boxSprite is the status box under the map, drawn as one image: the same
// entries and keys as the terminal-text box, in Menlo.
func (a *App) boxSprite(th Theme) sprite {
	entries, keys := a.boxEntries(th), a.boxKeys()
	cw, ch := a.cellW, a.cellH
	size := a.textSize()
	faint := th.Faint

	// layout sets out one entry's runs, returning where each starts. Menlo
	// is fixed-width, so spaces line up with the terminal's cells.
	layout := func(e boxEntry) (runs []textRun, xs []float64, width float64) {
		add := func(r textRun) {
			xs = append(xs, width)
			runs = append(runs, r)
			width += a.ty.Width(r)
		}
		if e.code == "" { // the "nothing connected" message
			add(textRun{text: e.tag, size: size, col: faint, italic: true})
			return
		}
		add(textRun{text: e.code + " ", size: size, col: e.col, bold: true})
		add(textRun{text: e.tag, size: size, col: faint, italic: true})
		if e.note != "" {
			add(textRun{text: " · ", size: size, col: faint})
			add(textRun{text: e.note, size: size, col: e.noteCol, bold: e.alert})
		}
		return
	}

	left, top, bottom := 1.5*cw, 0.5*ch, 3.5*ch
	pad, between := 1.0*cw, 3*cw
	room := float64(a.cols)*cw - left - 2*pad - 2*cw
	var rows [2][]boxEntry
	var widths [2]float64
	r := 0
	for _, e := range entries {
		_, _, n := layout(e)
		if widths[r] > 0 && widths[r]+between+n > room {
			if r == 1 {
				break
			}
			r++
		}
		if widths[r] > 0 {
			widths[r] += between
		}
		widths[r] += n
		rows[r] = append(rows[r], e)
	}
	keysRun := textRun{text: keys, size: size, col: faint}
	keysW := a.ty.Width(keysRun)
	inner := math.Max(math.Max(widths[0], widths[1]), keysW+cw)
	right := left + 2*pad + inner
	w, h := int(math.Ceil(right+2)), int(math.Ceil(4*ch))
	cap := a.ty.CapHeight(size)
	edge := th.Faint.Mix(th.Paper, 0.55)

	return sprite{
		slot: boxSlot, id: boxID, z: zText,
		sig: fmt.Sprint(entries, keys, th.Paper, w, h),
		x:   0, y: float64(a.mapRows) * ch,
		draw: func() *Canvas {
			c := NewCanvas(w, h)
			kx := left + pad
			c.Stroke(boxPath(left, top, right, bottom, 0.45*ch, kx-0.35*cw, kx+keysW+0.35*cw),
				math.Max(1, ch*0.045), edge, 1, Dash{})
			for i, row := range rows {
				x, base := left+pad, (1.5+float64(i))*ch+cap/2
				for j, e := range row {
					if j > 0 {
						x += between
					}
					runs, xs, n := layout(e)
					for k, r := range runs {
						a.ty.Draw(c, x+xs[k], base, r, 1)
					}
					x += n
				}
			}
			a.ty.Draw(c, kx, bottom+cap/2, keysRun, 1)
			return c
		},
	}
}

// boxPath is the outline of a box with rounded corners, open on its bottom
// edge between gapFrom and gapTo so the keys can sit in the border.
func boxPath(x0, y0, x1, y1, rr, gapFrom, gapTo float64) []Pt {
	pts := []Pt{{gapTo, y1}}
	arc := func(cx, cy, from, to float64) {
		for i := 0; i <= 8; i++ {
			t := from + (to-from)*float64(i)/8
			pts = append(pts, Pt{cx + rr*math.Cos(t), cy + rr*math.Sin(t)})
		}
	}
	arc(x1-rr, y1-rr, math.Pi/2, 0)
	arc(x1-rr, y0+rr, 0, -math.Pi/2)
	arc(x0+rr, y0+rr, -math.Pi/2, -math.Pi)
	arc(x0+rr, y1-rr, math.Pi, math.Pi/2)
	return append(pts, Pt{gapFrom, y1})
}
