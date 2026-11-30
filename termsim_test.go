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
