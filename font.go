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

// Text on the map is drawn as pixels in Helvetica Neue Condensed Bold, the
// nearest face macOS ships to the condensed Helvetica of a New York subway
// map. A terminal draws every character in its own fixed-width font, so the
// only way to use another is to draw the text ourselves, like the map.
//
// The font is read from the system when Trackside starts and is never
// bundled. Where it's missing (Linux, say), and in braille mode, text stays
// terminal text. TRACKSIDE_FONT=terminal turns it off.
const fontName = "Helvetica Neue Condensed Bold"

var fontPaths = []string{"/System/Library/Fonts/HelveticaNeue.ttc"}

var (
	fontOnce sync.Once
	fontFace *sfnt.Font
)

// loadFont finds the face by its full name (its place in the collection
// differs between macOS versions). nil means it isn't available.
func loadFont() *sfnt.Font {
	fontOnce.Do(func() {
		if os.Getenv("TRACKSIDE_FONT") == "terminal" {
			return
		}
		for _, p := range fontPaths {
			data, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			relabelCmaps(data)
			coll, err := opentype.ParseCollection(data)
			if err != nil {
				continue
			}
			for i := 0; i < coll.NumFonts(); i++ {
				f, err := coll.Font(i)
				if err != nil {
					continue
				}
				if name, _ := f.Name(nil, sfnt.NameIDFull); name == fontName {
					fontFace = f
					return
				}
			}
		}
	})
	return fontFace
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

// Type sets text in one font at whatever sizes the window needs.
type Type struct {
	f     *sfnt.Font
	faces map[float64]font.Face
	buf   sfnt.Buffer
}

func NewType(f *sfnt.Font) *Type { return &Type{f: f, faces: map[float64]font.Face{}} }

// textRun is a stretch of text in one style. Tags are slanted: macOS has no
// condensed italic, so the slant is made by shearing the upright letters.
type textRun struct {
	text    string
	size    float64 // em size in pixels
	col     RGB
	oblique bool
}

// slant is how far an oblique letter leans: pixels across per pixel up.
const slant = 0.2

func (t *Type) face(size float64) font.Face {
	size = math.Round(size*4) / 4
	if f, ok := t.faces[size]; ok {
		return f
	}
	f, err := opentype.NewFace(t.f, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		return nil
	}
	t.faces[size] = f
	return f
}

// Has reports whether the font has a letter for every character in s.
func (t *Type) Has(s string) bool {
	for _, r := range s {
		if i, err := t.f.GlyphIndex(&t.buf, r); err != nil || i == 0 {
			return false
		}
	}
	return true
}

// Width is how far the text advances, in pixels.
func (t *Type) Width(r textRun) float64 {
	f := t.face(r.size)
	if f == nil {
		return 0
	}
	return float64(font.MeasureString(f, r.text)) / 64
}

// CapHeight is the height of a capital letter at em size `size`.
func (t *Type) CapHeight(size float64) float64 {
	f := t.face(size)
	if f == nil {
		return size * 0.7
	}
	if m := f.Metrics(); m.CapHeight > 0 {
		return float64(m.CapHeight) / 64
	}
	return size * 0.7
}

// Draw paints r onto c with its baseline at y, starting at x, and returns
// where the next run starts.
func (t *Type) Draw(c *Canvas, x, y float64, r textRun, alpha float32) float64 {
	f := t.face(r.size)
	if f == nil || r.text == "" {
		return x
	}
	m := f.Metrics()
	asc, desc := m.Ascent.Ceil(), m.Descent.Ceil()
	adv := float64(font.MeasureString(f, r.text)) / 64
	lean := 0
	if r.oblique {
		lean = int(math.Ceil(float64(asc)*slant)) + 1
	}
	// Draw into a coverage mask first, with the pen at a fraction of a pixel
	// so text lands exactly where it's asked to.
	x0 := int(math.Floor(x)) - 1
	mw, mh := int(math.Ceil(adv))+3+lean, asc+desc+2
	mask := image.NewAlpha(image.Rect(0, 0, mw, mh))
	d := font.Drawer{Dst: mask, Src: image.Opaque, Face: f,
		Dot: fixed.Point26_6{X: fixed.Int26_6((x - float64(x0)) * 64), Y: fixed.I(asc + 1)}}
	d.DrawString(r.text)
	top := int(math.Round(y)) - asc - 1
	for my := 0; my < mh; my++ {
		cy := top + my
		if cy < 0 || cy >= c.H {
			continue
		}
		// An oblique row is shifted right by how far it sits above the baseline.
		shift := 0.0
		if r.oblique {
			shift = (float64(asc+1-my) - 0.5) * slant
		}
		for mx := 0; mx < mw; mx++ {
			cx := x0 + mx
			if cx < 0 || cx >= c.W {
				continue
			}
			a := float32(mask.Pix[my*mask.Stride+mx]) / 255
			if r.oblique {
				a = sampleRow(mask, my, float64(mx)-shift)
			}
			if a > 0 {
				c.put(cx, cy, r.col, a*alpha)
			}
		}
	}
	return x + adv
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
