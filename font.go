package main

import (
	"image"
	"math"
	"os"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Text on the map is drawn as pixels in Menlo, the Mac's standard terminal
// font, sized so every letter is exactly one terminal cell wide: it reads as
// terminal text, but can have what terminal text can't — a halo that clears
// the streets behind it, so words sit in the map rather than on top of it.
//
// The font is read from the system when Trackside starts and is never
// bundled. Where it's missing (Linux, say), and in braille mode, text stays
// terminal text. TRACKSIDE_FONT=terminal turns it off.
const fontFile = "/System/Library/Fonts/Menlo.ttc"

// fontSet is one family's styles. Only regular is required; a missing style
// falls back to it (italic by slanting the upright letters).
type fontSet struct {
	regular, bold, italic, boldItalic *sfnt.Font
}

var (
	fontOnce sync.Once
	fonts    *fontSet
)

// loadFont reads the family's styles by their full names (their order in
// the collection isn't fixed). nil means the font isn't available.
func loadFont() *fontSet {
	fontOnce.Do(func() {
		if os.Getenv("TRACKSIDE_FONT") == "terminal" {
			return
		}
		data, err := os.ReadFile(fontFile)
		if err != nil {
			return
		}
		relabelCmaps(data)
		coll, err := opentype.ParseCollection(data)
		if err != nil {
			return
		}
		set := &fontSet{}
		for i := 0; i < coll.NumFonts(); i++ {
			f, err := coll.Font(i)
			if err != nil {
				continue
			}
			switch name, _ := f.Name(nil, sfnt.NameIDFull); name {
			case "Menlo Regular":
				set.regular = f
			case "Menlo Bold":
				set.bold = f
			case "Menlo Italic":
				set.italic = f
			case "Menlo Bold Italic":
				set.boldItalic = f
			}
		}
		if set.regular != nil {
			fonts = set
		}
	})
	return fonts
}

// relabelCmaps fixes, in memory, a label Go's font reader doesn't accept.
// Most faces in Apple's Helvetica Neue mark their character map as
// "Unicode 1.1"; the map itself is the ordinary format 4 table that Go reads
// for "Unicode 2.0, BMP", so relabelling it changes nothing about the
// letters. data is a single font or a collection; the file isn't touched.
func relabelCmaps(data []byte) {
	u16 := func(o int) int {
		if o < 0 || o+2 > len(data) {
			return -1
		}
		return int(data[o])<<8 | int(data[o+1])
	}
	u32 := func(o int) int {
		if o < 0 || o+4 > len(data) {
			return -1
		}
		return int(data[o])<<24 | int(data[o+1])<<16 | int(data[o+2])<<8 | int(data[o+3])
	}
	faces := []int{0}
	if len(data) >= 12 && string(data[:4]) == "ttcf" {
		faces = faces[:0]
		for i, n := 0, u32(8); i < n && i < 256; i++ {
			faces = append(faces, u32(12+4*i))
		}
	}
	for _, f := range faces {
		for i, n := 0, u16(f+4); i < n && i < 512; i++ {
			rec := f + 12 + 16*i
			if rec+16 > len(data) || string(data[rec:rec+4]) != "cmap" {
				continue
			}
			cmap := u32(rec + 8)
			for j, m := 0, u16(cmap+2); j < m && j < 64; j++ {
				enc := cmap + 4 + 8*j
				pid, psid, sub := u16(enc), u16(enc+2), u32(enc+4)
				if pid == 0 && psid >= 0 && psid <= 2 && u16(cmap+sub) == 4 {
					data[enc+3] = 3 // Unicode 2.0, BMP only
				}
			}
		}
	}
}

// Type sets text in one font family at whatever sizes the window needs.
type Type struct {
	set   *fontSet
	faces map[faceKey]font.Face
	buf   sfnt.Buffer
}

type faceKey struct {
	f    *sfnt.Font
	size float64
}

func NewType(set *fontSet) *Type { return &Type{set: set, faces: map[faceKey]font.Face{}} }

// textRun is a stretch of text in one style. halo, if set, is the width in
// pixels of an outline in haloCol drawn around the letters first.
type textRun struct {
	text         string
	size         float64 // em size in pixels
	col          RGB
	bold, italic bool
	halo         float64
	haloCol      RGB
}

// slant is how far a slanted letter leans (pixels across per pixel up), for
// a family without a real italic.
const slant = 0.2

// font picks the style for a run, and whether it has to be slanted by hand.
func (t *Type) font(r textRun) (*sfnt.Font, bool) {
	s := t.set
	switch {
	case r.bold && r.italic && s.boldItalic != nil:
		return s.boldItalic, false
	case r.italic && s.italic != nil && !r.bold:
		return s.italic, false
	case r.bold && s.bold != nil:
		return s.bold, r.italic
	}
	return s.regular, r.italic
}

func (t *Type) face(f *sfnt.Font, size float64) font.Face {
	key := faceKey{f, size} // exact: rounding the size would make fixed-width letters drift off the cells
	if fc, ok := t.faces[key]; ok {
		return fc
	}
	fc, err := opentype.NewFace(f, &opentype.FaceOptions{Size: key.size, DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		return nil
	}
	t.faces[key] = fc
	return fc
}

// Has reports whether the font has a letter for every character in s.
func (t *Type) Has(s string) bool {
	for _, r := range s {
		if i, err := t.set.regular.GlyphIndex(&t.buf, r); err != nil || i == 0 {
			return false
		}
	}
	return true
}

// EmForCell is the font size at which one letter is w pixels wide: the
// width of a terminal cell, so the text lines up like terminal text.
func (t *Type) EmForCell(w float64) float64 {
	fc := t.face(t.set.regular, 100)
	if fc == nil {
		return w / 0.6
	}
	adv, ok := fc.GlyphAdvance('0')
	if !ok || adv <= 0 {
		return w / 0.6
	}
	return w * 100 / (float64(adv) / 64)
}

// Width is how far the text advances, in pixels.
func (t *Type) Width(r textRun) float64 {
	f, _ := t.font(r)
	fc := t.face(f, r.size)
	if fc == nil {
		return 0
	}
	return float64(font.MeasureString(fc, r.text)) / 64
}

// CapHeight is the height of a capital letter at em size `size`.
func (t *Type) CapHeight(size float64) float64 {
	fc := t.face(t.set.regular, size)
	if fc == nil {
		return size * 0.7
	}
	if m := fc.Metrics(); m.CapHeight > 0 {
		return float64(m.CapHeight) / 64
	}
	return size * 0.7
}

// Draw paints r onto c with its baseline at y, starting at x, and returns
// where the next run starts.
func (t *Type) Draw(c *Canvas, x, y float64, r textRun, alpha float32) float64 {
	f, shear := t.font(r)
	fc := t.face(f, r.size)
	if fc == nil || r.text == "" {
		return x
	}
	m := fc.Metrics()
	asc, desc := m.Ascent.Ceil(), m.Descent.Ceil()
	adv := float64(font.MeasureString(fc, r.text)) / 64
	lean := 0
	if shear {
		lean = int(math.Ceil(float64(asc)*slant)) + 1
	}
	pad := int(math.Ceil(r.halo)) + 1 // room for the halo all round
	// Draw into a coverage mask first, with the pen at a fraction of a pixel
	// so text lands exactly where it's asked to.
	x0 := int(math.Floor(x)) - 1 - pad
	gw, gh := int(math.Ceil(adv))+3+lean, asc+desc+2
	glyphs := image.NewAlpha(image.Rect(0, 0, gw, gh))
	d := font.Drawer{Dst: glyphs, Src: image.Opaque, Face: fc,
		Dot: fixed.Point26_6{X: fixed.Int26_6((x - float64(x0+pad)) * 64), Y: fixed.I(asc + 1)}}
	d.DrawString(r.text)
	mw, mh := gw+2*pad, gh+2*pad
	mask := make([]float32, mw*mh)
	for my := 0; my < gh; my++ {
		shift := 0.0
		if shear { // a slanted row moves right by how far it sits above the baseline
			shift = (float64(asc+1-my) - 0.5) * slant
		}
		for mx := 0; mx < gw; mx++ {
			v := float32(glyphs.Pix[my*glyphs.Stride+mx]) / 255
			if shear {
				v = sampleRow(glyphs, my, float64(mx)-shift)
			}
			mask[(my+pad)*mw+mx+pad] = v
		}
	}
	top := int(math.Round(y)) - asc - 1 - pad
	paint := func(m []float32, col RGB) {
		for my := 0; my < mh; my++ {
			cy := top + my
			if cy < 0 || cy >= c.H {
				continue
			}
			for mx := 0; mx < mw; mx++ {
				cx := x0 + mx
				if cx < 0 || cx >= c.W {
					continue
				}
				if a := m[my*mw+mx]; a > 0 {
					c.put(cx, cy, col, a*alpha)
				}
			}
		}
	}
	if r.halo > 0 {
		paint(dilate(mask, mw, mh, r.halo), r.haloCol)
	}
	paint(mask, r.col)
	return x + adv
}

// dilate grows a coverage mask by rad pixels all round: the halo's shape.
func dilate(m []float32, w, h int, rad float64) []float32 {
	out := make([]float32, len(m))
	ri := int(math.Ceil(rad))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			best := float32(0)
			for dy := -ri; dy <= ri; dy++ {
				for dx := -ri; dx <= ri; dx++ {
					sx, sy := x+dx, y+dy
					if sx < 0 || sy < 0 || sx >= w || sy >= h {
						continue
					}
					v := m[sy*w+sx]
					if v == 0 {
						continue
					}
					// Fade over the last pixel of the radius, for a soft edge.
					if dist := math.Hypot(float64(dx), float64(dy)); dist > rad {
						v *= float32(math.Max(0, 1-(dist-rad)))
					}
					best = max(best, v)
				}
			}
			out[y*w+x] = best
		}
	}
	return out
}

// sampleRow reads row y of the mask at a fractional x, blending the two
// nearest pixels.
func sampleRow(m *image.Alpha, y int, x float64) float32 {
	x0 := int(math.Floor(x))
	f := float32(x - float64(x0))
	at := func(x int) float32 {
		if x < 0 || x >= m.Rect.Dx() {
			return 0
		}
		return float32(m.Pix[y*m.Stride+x]) / 255
	}
	return at(x0)*(1-f) + at(x0+1)*f
}

// DrawRuns paints runs one after another and returns where they end.
func (t *Type) DrawRuns(c *Canvas, x, y float64, runs []textRun, alpha float32) float64 {
	for _, r := range runs {
		x = t.Draw(c, x, y, r, alpha)
	}
	return x
}

// RunsWidth is the width of runs set one after another.
func (t *Type) RunsWidth(runs []textRun) float64 {
	w := 0.0
	for _, r := range runs {
		w += t.Width(r)
	}
	return w
}
