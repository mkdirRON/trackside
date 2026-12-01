package main

import "testing"

func TestTermGridReplaysOutput(t *testing.T) {
	g := newTermGrid(10, 3, RGB{1, 1, 1}, RGB{0, 0, 0})
	g.Write([]byte("\x1b[?2026h\x1b[2;3H\x1b[38;2;255;0;0m\x1b[48;2;0;0;255m\x1b[1mAB\x1b[0m⠁\x1b_Ga=p,i=1\x1b\\C\x1b[?2026l"))
	at := func(row, col int) termCell { return g.cells[row*g.cols+col] }
	if c := at(1, 2); c.r != 'A' || c.fg != (RGB{1, 0, 0}) || c.bg != (RGB{0, 0, 1}) || !c.bold {
		t.Errorf("A: %+v", c)
	}
	if c := at(1, 4); c.r != '⠁' || c.bold || c.fg != (RGB{1, 1, 1}) {
		t.Errorf("after reset: %+v", c)
	}
	if c := at(1, 5); c.r != 'C' {
		t.Errorf("a graphics command should be skipped, got %q at its place", c.r)
	}
	g.Write([]byte("\x1b[2;1H\x1b[48;2;0;255;0m\x1b[2K"))
	if c := at(1, 2); c.r != ' ' || c.bg != (RGB{0, 1, 0}) {
		t.Errorf("erased line: %+v", c)
	}
	if c := g.Render(nil, 4, 8); c.W != 40 || c.H != 24 {
		t.Errorf("rendered %dx%d", c.W, c.H)
	}
}

// Drawn in macOS Terminal's braille font, a full braille cell's dots sit
// inside the cell, leaving a gap at its edges, as they do in Terminal.
func TestTermGridDrawsBrailleLikeTerminal(t *testing.T) {
	set := loadFont()
	if set == nil || appleBraille() == nil {
		t.Skip("Menlo or Apple Braille isn't on this system")
	}
	paper, ink := RGB{1, 1, 1}, RGB{0, 0, 0}
	g := newTermGrid(1, 1, ink, paper)
	g.Write([]byte("⣿"))
	const cw, ch = 16, 32
	c := g.Render(NewType(set), cw, ch)
	inked := func(x, y int) bool { return c.Pix[(y*c.W+x)*4] < 0.9 }
	dots := 0
	for y := 0; y < ch; y++ {
		for x := 0; x < cw; x++ {
			if inked(x, y) {
				dots++
				if x == 0 || y == 0 || x == cw-1 || y == ch-1 {
					t.Fatalf("a dot touches the cell's edge at (%d, %d): neighbouring cells would join up", x, y)
				}
			}
		}
	}
	if dots < 20 {
		t.Errorf("only %d inked pixels: the braille didn't draw", dots)
	}
}
