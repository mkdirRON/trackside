package main

import (
	"bufio"
	"fmt"
	"math"
)

// Map text in pixel mode, set in Helvetica Neue Condensed (see font.go):
// each line's marker (its letter in a ring, then its tag) and the status
// box under the map. Each is one small image, drawn and sent again only when
// what it says changes.

// Text sizes, as a fraction of a terminal cell's height (tags and the status
// box) or of the marker ring's width (a line's letter).
const (
	textEm   = 0.74
	letterEm = 0.62
)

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
			c := s.draw()
			buf := make([]byte, c.W*c.H*4)
			c.RGBA8(buf)
			if err := a.k.uploadSmall(w, s.id, 32, c.W, c.H, buf); err != nil {
				return err
			}
			delete(a.k.placed, s.slot) // a new picture under the same id: place it again
			a.textSig[s.slot] = s.sig
		}
		a.k.place(w, s.slot, s.id, s.x, s.y, a.cellW, a.cellH, s.z)
		shown[s.slot] = true
	}
	for slot := range a.textSig {
		if !shown[slot] {
			a.k.hide(w, slot)
		}
	}
	return nil
}

// tagGap is the space between a marker's ring and its tag.
func (a *App) tagGap() float64 { return 0.7 * a.cellW }

func (a *App) tagRun(tag string, th Theme) textRun {
	return textRun{tag, a.cellH * textEm, th.Faint, true}
}

// markerCells is how many cells a marker covers, from its letter's cell to
// the end of its tag. Layout works in cells, so it's rounded up.
func (a *App) markerCells(tag string) int {
	if a.ty == nil {
		return 3 + len([]rune(tag)) // letter, two spaces, tag
	}
	t := a.tagRun(tag, Theme{})
	end := float64(a.markerSize())/2 + a.tagGap() + a.ty.Width(t) + t.size*slant // from the letter cell's centre
	return 1 + int(math.Ceil(end/a.cellW-0.5))
}

// markerSprite is a line's marker: its letter in a ring of the line's colour,
// then its tag in light, slanted type.
func (a *App) markerSprite(m marker, th Theme) sprite {
	ln := a.sc.Lines[m.line]
	d := float64(a.markerSize())
	letter := textRun{ln.Code, d * letterEm, ln.Color, false}
	tag := a.tagRun(m.tag, th)
	tagX := d + a.tagGap()
	w := int(math.Ceil(tagX + a.ty.Width(tag) + tag.size*slant + 2))
	h := int(math.Ceil(d)) + 2
	cx, cy := (float64(m.col)-0.5)*a.cellW, (float64(m.row)-0.5)*a.cellH
	dim := a.r.Dim
	return sprite{
		slot: markerSlot + m.line, id: markerID + m.line, z: zMarker,
		sig: fmt.Sprint(ln.Code, m.tag, ln.Color, th.Paper, dim, w, h),
		x:   cx - d/2, y: cy - d/2,
		draw: func() *Canvas {
			c := NewCanvas(w, h)
			mid := d / 2
			drawMarkerRing(c, mid, mid, d, ln.Color, th.StationFill)
			a.ty.Draw(c, mid-a.ty.Width(letter)/2, mid+a.ty.CapHeight(letter.size)/2, letter, 1)
			a.ty.Draw(c, tagX, mid+a.ty.CapHeight(tag.size)/2, tag, 1)
			c.Tint(th.Paper, dim)
			return c
		},
	}
}

// boxSprite is the status box under the map, drawn as one image: the same
// entries and keys as the terminal-text box, in Helvetica.
func (a *App) boxSprite(th Theme) sprite {
	entries, keys := a.boxEntries(th), a.boxKeys()
	cw, ch := a.cellW, a.cellH
	size := ch * textEm
	faint := th.Faint
	gap := 0.45 * cw // between a line's letter and its tag

	// layout sets out one entry's runs, returning where each starts.
	layout := func(e boxEntry) (runs []textRun, xs []float64, width float64) {
		add := func(r textRun, space float64) {
			xs = append(xs, width)
			runs = append(runs, r)
			width += a.ty.Width(r) + space
		}
		if e.code == "" { // the "nothing connected" message
			add(textRun{e.tag, size, faint, true}, size*slant)
			return
		}
		add(textRun{e.code, size, e.col, false}, gap)
		add(textRun{e.tag, size, faint, true}, size*slant)
		if e.note != "" {
			add(textRun{" · ", size, faint, false}, 0)
			add(textRun{e.note, size, e.noteCol, false}, 0)
		}
		return
	}

	left, top, bottom := 1.5*cw, 0.5*ch, 3.5*ch
	pad, between := 1.1*cw, 1.6*cw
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
	keysRun := textRun{keys, size, faint, false}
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
