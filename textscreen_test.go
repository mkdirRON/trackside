package main

import (
	"bufio"
	"bytes"
	"regexp"
	"testing"
	"time"
	"unicode/utf8"
)

var csiSeq = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

// shownText is what output puts on screen, escape sequences aside.
func shownText(b []byte) int { return utf8.RuneCount(csiSeq.ReplaceAll(b, nil)) }

// Sent as changes, a frame still leaves the screen showing exactly the
// frame, and a cell that didn't change isn't sent again.
func TestTextScreenSendsOnlyChanges(t *testing.T) {
	const cols, rows = 12, 3
	a := []byte("\x1b[1;1H\x1b[48;2;250;250;250mhello\x1b[2;3H\x1b[1m\x1b[38;2;200;0;0mbold\x1b[0m\x1b[3;1H\x1b[48;2;0;0;90m\x1b[2K")
	b := []byte("\x1b[1;1H\x1b[48;2;250;250;250mhelp!\x1b[2;3H\x1b[1m\x1b[38;2;200;0;0mbold\x1b[0m\x1b[3;1H\x1b[48;2;0;0;90m\x1b[2K")

	var s textScreen
	var out1, out2 bytes.Buffer
	w := bufio.NewWriter(&out1)
	s.send(w, a, cols, rows)
	w.Flush()
	w = bufio.NewWriter(&out2)
	s.send(w, b, cols, rows)
	w.Flush()

	screen := newTermGrid(cols, rows, RGB{1, 1, 1}, RGB{0, 0, 0})
	screen.Write(out1.Bytes())
	screen.Write(out2.Bytes())
	want := newTermGrid(cols, rows, RGB{1, 1, 1}, RGB{0, 0, 0})
	want.Write(b)
	for i := range want.cells {
		if screen.cells[i] != want.cells[i] {
			t.Errorf("cell %d: shows %+v, want %+v", i, screen.cells[i], want.cells[i])
		}
	}
	if n := shownText(out2.Bytes()); n != 2 { // "p!" over "lo"
		t.Errorf("the second frame sent %d cells, want 2: %q", n, out2.String())
	}
}

// In braille, a frame where nothing moved sends nothing on the map: no map
// dots drawn under the menu card or a label, then covered again. (The
// status box under the map can change with the clock: its "prompted" note
// lasts five seconds.)
func TestBrailleFrameWithNoChangesSendsNothing(t *testing.T) {
	for _, screen := range []string{screenMenu, screenMap} {
		live, demo := NewScene(), demoAt(5)
		a := &App{sc: demo, live: live, demo: demo, screen: screen, mode: "braille", theme: "day",
			k: &kitty{none: true, placed: map[int]int{}}, rebuilt: make(chan *Renderer, 1)}
		var out bytes.Buffer
		w := bufio.NewWriter(&out)
		if err := a.layout(w); err != nil {
			t.Fatal(err)
		}
		if err := a.draw(w); err != nil {
			t.Fatal(err)
		}
		w.Flush()
		if n := shownText(out.Bytes()); n < a.cols*a.mapRows {
			t.Fatalf("%s: the first frame sent only %d cells", screen, n)
		}
		out.Reset()
		a.lastBraille = time.Time{} // as if the next frame is due
		if err := a.draw(w); err != nil {
			t.Fatal(err)
		}
		w.Flush()
		// Replay it onto a screen of marked cells: any cell it sends loses
		// its mark.
		g := newTermGrid(a.cols, a.rows, RGB{}, RGB{})
		for i := range g.cells {
			g.cells[i].r = 0
		}
		g.Write(out.Bytes())
		sent := 0
		for i := 0; i < a.cols*a.mapRows; i++ {
			if g.cells[i].r != 0 {
				sent++
			}
		}
		if sent > 0 {
			t.Errorf("%s: a frame with nothing moving sent %d map cells", screen, sent)
		}
	}
}
