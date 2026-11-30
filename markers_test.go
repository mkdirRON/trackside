package main

import "testing"

// No marker may sit on its own line, whatever the window's shape: a
// half-screen window once pushed the F line's tag back over the line. Checked
// with terminal text (braille) and, where the font is installed, with the
// Helvetica markers of pixel mode, whose widths are measured rather than
// counted.
func TestMarkersStayOffTheirLines(t *testing.T) {
	sizes := [][2]int{{200, 56}, {100, 60}, {96, 64}, {90, 50}, {80, 45}, {140, 40}}
	for _, size := range sizes {
		checkMarkers(t, size[0], size[1], nil)
	}
	f := loadFont()
	if f == nil {
		t.Log("Helvetica Neue Condensed Bold isn't installed: pixel-mode markers not checked")
		return
	}
	for _, size := range sizes {
		checkMarkers(t, size[0], size[1], NewType(f))
	}
}

func checkMarkers(t *testing.T, cols, rows int, ty *Type) {
	t.Helper()
	a := newTestApp()
	a.sc = a.demo
	d := NewDemo()
	for _, e := range d.Tick(0) {
		a.demo.Apply(e)
	}
	a.cols, a.rows, a.mapRows = cols, rows, rows-4
	mode := "braille"
	if ty == nil {
		a.r = NewRenderer(a.sc, cols*2, a.mapRows*4, brailleStyle, themes["day"], a.sc.LineStyles())
	} else { // a small pixel cell keeps the test quick; layout is in cells either way
		mode = "pixel"
		a.ty, a.cellW, a.cellH = ty, 7, 15
		a.r = NewRenderer(a.sc, cols*7, a.mapRows*15, pixelStyle, themes["day"], a.sc.LineStyles())
	}
	cellW := float64(a.r.W) / float64(cols)
	for _, m := range a.markers() {
		ln := a.sc.Lines[m.line]
		width := a.markerCells(m.tag)
		if m.col < 2 || m.col+width-1 > cols {
			t.Errorf("%s %dx%d: %s marker runs off the window (col %d, width %d)", mode, cols, rows, ln.Code, m.col, width)
		}
		// For lines that start vertically (the marker sits beside them),
		// the line's column must stay clear of the marker's text.
		if ln.BadgeSide == "r" || ln.BadgeSide == "l" {
			x := int(a.r.V.P(a.entry(ln)).X/cellW) + 1
			if x >= m.col && x <= m.col+width-1 {
				t.Errorf("%s %dx%d: %s line (col %d) runs through its marker (cols %d–%d)", mode, cols, rows, ln.Code, x, m.col, m.col+width-1)
			}
		}
	}
}
