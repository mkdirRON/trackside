package main

import (
	"image"
	"os"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// termGrid is a tiny terminal: just enough of one to replay what Trackside
// writes in braille mode (cursor moves, colours, erasing, text). Braille
// mode uses it to work out which cells a frame changes (textscreen.go), and
// snapshots to draw braille mode as a picture, exactly as a terminal would.
type termGrid struct {
	cols, rows   int
	cells        []termCell
	row, col     int
	fg, bg       RGB
	bold, italic bool
	defFG, defBG RGB
}

type termCell struct {
	r            rune
	fg, bg       RGB
	bold, italic bool
}

func newTermGrid(cols, rows int, fg, bg RGB) *termGrid {
	g := &termGrid{cols: cols, rows: rows, cells: make([]termCell, cols*rows), fg: fg, bg: bg, defFG: fg, defBG: bg}
	g.erase(0, len(g.cells))
	return g
}

func (g *termGrid) erase(from, to int) {
	for i := from; i < to; i++ {
		g.cells[i] = termCell{r: ' ', fg: g.fg, bg: g.bg}
	}
}

// Write replays terminal output. Anything it doesn't understand (graphics,
// modes) is skipped.
func (g *termGrid) Write(b []byte) {
	for i := 0; i < len(b); {
		switch {
		case b[i] == 0x1b && i+1 < len(b) && b[i+1] == '[':
			j := i + 2
			for j < len(b) && (b[j] < 0x40 || b[j] > 0x7e) {
				j++
			}
			if j < len(b) {
				g.csi(string(b[i+2:j]), b[j])
			}
			i = j + 1
		case b[i] == 0x1b && i+1 < len(b) && b[i+1] == '_': // a graphics command
			j := strings.Index(string(b[i:]), "\x1b\\")
			if j < 0 {
				return
			}
			i += j + 2
		case b[i] == 0x1b:
			i += 2
		case b[i] == '\n':
			g.row, g.col = g.row+1, 0
			i++
		case b[i] == '\r':
			g.col = 0
			i++
		default:
			r, n := utf8.DecodeRune(b[i:])
			if g.row >= 0 && g.row < g.rows && g.col >= 0 && g.col < g.cols {
				g.cells[g.row*g.cols+g.col] = termCell{r, g.fg, g.bg, g.bold, g.italic}
			}
			g.col++
			i += n
		}
	}
}

func (g *termGrid) csi(params string, final byte) {
	if strings.HasPrefix(params, "?") { // private modes: nothing to draw
		return
	}
	var ps []int
	for _, p := range strings.Split(params, ";") {
		n, _ := strconv.Atoi(p)
		ps = append(ps, n)
	}
	switch final {
	case 'H':
		g.row, g.col = 0, 0
		if len(ps) > 0 && ps[0] > 0 {
			g.row = ps[0] - 1
		}
		if len(ps) > 1 && ps[1] > 0 {
			g.col = ps[1] - 1
		}
	case 'J': // the whole screen
		g.erase(0, len(g.cells))
	case 'K': // the whole line
		if g.row >= 0 && g.row < g.rows {
			g.erase(g.row*g.cols, (g.row+1)*g.cols)
		}
	case 'm':
		for i := 0; i < len(ps); i++ {
			switch p := ps[i]; {
			case p == 0:
				g.fg, g.bg, g.bold, g.italic = g.defFG, g.defBG, false, false
			case p == 1:
				g.bold = true
			case p == 22:
				g.bold = false
			case p == 3:
				g.italic = true
			case p == 23:
				g.italic = false
			case p == 39:
				g.fg = g.defFG
			case p == 49:
				g.bg = g.defBG
			case (p == 38 || p == 48) && i+4 < len(ps) && ps[i+1] == 2:
				c := RGB{float32(ps[i+2]) / 255, float32(ps[i+3]) / 255, float32(ps[i+4]) / 255}
				if p == 38 {
					g.fg = c
				} else {
					g.bg = c
				}
				i += 4
			}
		}
	}
}

// brailleFontFile is the font macOS Terminal draws braille with: its
// monospaced fonts have no braille, so it falls back to this one. Its dots
// sit well inside the cell, so there are gaps between neighbouring cells,
// and a line of braille looks dotted rather than solid.
const brailleFontFile = "/System/Library/Fonts/Apple Braille.ttf"

var (
	brailleOnce sync.Once
	brailleFont *sfnt.Font
)

// appleBraille is macOS Terminal's braille font, or nil if it isn't here.
func appleBraille() *sfnt.Font {
	brailleOnce.Do(func() {
		data, err := os.ReadFile(brailleFontFile)
		if err != nil {
			return
		}
		relabelCmaps(data)
		if f, err := sfnt.Parse(data); err == nil {
			brailleFont = f
		}
	})
	return brailleFont
}

// Render draws the grid with cells cw x ch pixels, as macOS Terminal would:
// text in the terminal font (Menlo, sized so a letter fills a cell), braille
// in Apple Braille at the same size, on the same baseline. Without those
// fonts, braille is drawn as evenly spaced dots and other text is left out.
func (g *termGrid) Render(ty *Type, cw, ch int) *Canvas {
	c := NewCanvas(g.cols*cw, g.rows*ch)
	size := 0.0
	var dots font.Face // braille, from Apple Braille
	base := float64(ch) * 0.75
	if ty != nil {
		size = ty.EmForCell(float64(cw))
		if f := appleBraille(); f != nil {
			dots, _ = opentype.NewFace(f, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingNone})
		}
		if fc := ty.face(ty.set.regular, size); fc != nil {
			m := fc.Metrics()
			asc, desc := float64(m.Ascent)/64, float64(m.Descent)/64
			base = asc + (float64(ch)-asc-desc)/2 // any extra line height is shared above and below
		}
	}
	disc := 0.36 * min(float64(cw)/2, float64(ch)/4)
	for row := 0; row < g.rows; row++ {
		for col := 0; col < g.cols; col++ {
			cell := g.cells[row*g.cols+col]
			x0, y0 := col*cw, row*ch
			for y := y0; y < y0+ch; y++ {
				for x := x0; x < x0+cw; x++ {
					c.put(x, y, cell.bg, 1)
				}
			}
			switch {
			case cell.r >= 0x2800 && cell.r <= 0x28ff && dots != nil:
				drawGlyph(c, dots, x0, y0, cw, ch, base, cell.r, cell.fg)
			case cell.r >= 0x2800 && cell.r <= 0x28ff:
				bits := int(cell.r - 0x2800)
				for dy := 0; dy < 4; dy++ {
					for dx := 0; dx < 2; dx++ {
						if bits&brailleBit[dy][dx] != 0 {
							c.Disc(float64(x0)+(float64(dx)+0.5)*float64(cw)/2, float64(y0)+(float64(dy)+0.5)*float64(ch)/4, disc, cell.fg, 1)
						}
					}
				}
			case cell.r != ' ' && ty != nil:
				run := textRun{text: string(cell.r), size: size, col: cell.fg, bold: cell.bold, italic: cell.italic}
				ty.Draw(c, float64(x0), float64(y0)+base, run, 1)
			}
		}
	}
	return c
}

// drawGlyph paints one character in face fc into the cell at (x0, y0), its
// baseline `base` pixels down from the cell's top. Like a terminal, it
// clips the character to its cell.
func drawGlyph(c *Canvas, fc font.Face, x0, y0, cw, ch int, base float64, r rune, col RGB) {
	mask := image.NewAlpha(image.Rect(0, 0, cw, ch))
	d := font.Drawer{Dst: mask, Src: image.Opaque, Face: fc, Dot: fixed.Point26_6{Y: fixed.Int26_6(base * 64)}}
	d.DrawString(string(r))
	for y := 0; y < ch; y++ {
		for x := 0; x < cw; x++ {
			if a := mask.Pix[y*mask.Stride+x]; a > 0 {
				c.put(x0+x, y0+y, col, float32(a)/255)
			}
		}
	}
}
