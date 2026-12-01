package main

import (
	"bufio"
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestQueryCellSize(t *testing.T) {
	for _, c := range []struct {
		replies     []string
		w, h        int
		ok          bool
		description string
	}{
		{[]string{"\x1b[6;34;15t", "\x1b[?62;22;52c"}, 15, 34, true, "answered"},
		{[]string{"\x1b[6;3", "4;15t\x1b[?62c"}, 15, 34, true, "answer split across reads"},
		{[]string{"q", "\x1b[6;34;15t\x1b[?1;2c"}, 15, 34, true, "a key pressed meanwhile"},
		{[]string{"\x1b[?62;22c"}, 0, 0, false, "terminal doesn't know CSI 16 t"},
	} {
		in := make(chan []byte, len(c.replies))
		for _, r := range c.replies {
			in <- []byte(r)
		}
		var out bytes.Buffer
		w, h, ok := queryCellSize(bufio.NewWriter(&out), in)
		if w != c.w || h != c.h || ok != c.ok {
			t.Errorf("%s: got %d×%d ok=%v, want %d×%d ok=%v", c.description, w, h, ok, c.w, c.h, c.ok)
		}
	}
}

// Images placed by cell must land where the map says, in a terminal whose
// cells are whole pixels and whose reported window size includes padding.
func TestPlacementsLandOnTheMap(t *testing.T) {
	const realW, realH, cols, rows, padX, padY = 15, 34, 110, 48, 8, 27
	xp, yp := float64(realW*cols+padX), float64(realH*rows+padY)
	for _, said := range [][2]int{{realW, realH}, {0, 0}} { // the terminal answered, or didn't
		cw, ch := cellSize(xp, yp, cols, rows, said[0], said[1])
		if cw != realW || ch != realH {
			t.Fatalf("said %v: cell %v×%v, want %d×%d", said, cw, ch, realW, realH)
		}
		k := &kitty{placed: map[int]int{}}
		for _, p := range [][2]float64{{3, 5}, {812.4, 300.9}, {1640, 1600}} {
			var out bytes.Buffer
			bw := bufio.NewWriter(&out)
			k.place(bw, 1, 7, p[0], p[1], cw, ch, 0)
			bw.Flush()
			var row, col, x, y int
			s := out.String()
			if _, err := fmt.Sscanf(s, "\x1b[%d;%dH\x1b_Ga=p,i=7,p=1,X=%d,Y=%d", &row, &col, &x, &y); err != nil {
				t.Fatalf("can't read placement %q: %v", s, err)
			}
			gotX, gotY := (col-1)*realW+x, (row-1)*realH+y
			if gotX != int(p[0]) || gotY != int(p[1]) {
				t.Errorf("said %v: placed at %v, lands at (%d,%d)", said, p, gotX, gotY)
			}
		}
	}
	// A nonsense answer (bigger than the window) is ignored.
	if cw, _ := cellSize(xp, yp, cols, rows, 40, realH); cw != realW {
		t.Errorf("trusted a cell wider than the window allows: %v", cw)
	}
}

// Ghostty can answer "\x1b[c" before the image questions: their answers
// must still count. A terminal without images answers only "\x1b[c".
func TestDetectGraphicsWaitsForLateAnswers(t *testing.T) {
	for _, c := range []struct {
		name         string
		replies      []string
		inline, file bool
	}{
		{"in order", []string{"\x1b_Gi=31;OK\x1b\\\x1b_Gi=32;OK\x1b\\\x1b[?62;22c"}, true, true},
		{"images answered last", []string{"\x1b[?62;22c", "\x1b_Gi=31;OK\x1b\\", "\x1b_Gi=32;OK\x1b\\"}, true, true},
		{"temp files refused", []string{"\x1b[?62;22c", "\x1b_Gi=31;EBADF:no\x1b\\\x1b_Gi=32;OK\x1b\\"}, true, false},
		{"no images at all", []string{"\x1b[?1;2c"}, false, false},
	} {
		in := make(chan []byte, 8)
		go func() {
			for i, r := range c.replies {
				if i > 0 {
					time.Sleep(30 * time.Millisecond) // arriving a little later
				}
				in <- []byte(r)
			}
		}()
		var out bytes.Buffer
		inline, file, answered := detectGraphics(bufio.NewWriter(&out), in)
		if inline != c.inline || file != c.file || !answered {
			t.Errorf("%s: inline=%v file=%v answered=%v, want %v %v true", c.name, inline, file, answered, c.inline, c.file)
		}
	}
}

// demoAt is the demo scene t seconds in.
func demoAt(t float64) *Scene {
	sc := NewScene()
	d := NewDemo()
	d.Start = time.Now().Add(-time.Duration(t * float64(time.Second)))
	for tt := 0.0; tt < t; tt += 1.0 / 30 {
		for _, e := range d.Tick(1.0 / 30) {
			sc.Apply(e)
		}
		sc.Update(1.0 / 30)
	}
	return sc
}

// In a terminal that can't show images, Trackside sends no image commands
// at all: macOS Terminal prints them as text.
func TestBrailleSendsNoImageCommands(t *testing.T) {
	live, demo := NewScene(), demoAt(5)
	a := &App{sc: demo, live: live, demo: demo, screen: screenMap, mode: "braille", theme: "day",
		k: &kitty{none: true, placed: map[int]int{}}, rebuilt: make(chan *Renderer, 1)}
	var out bytes.Buffer
	w := bufio.NewWriter(&out)
	if err := a.layout(w); err != nil {
		t.Fatal(err)
	}
	if err := a.draw(w); err != nil {
		t.Fatal(err)
	}
	a.k.deleteAll(w) // as on quitting
	w.Flush()
	if strings.Contains(out.String(), "\x1b_") {
		t.Error("an image command was sent")
	}
}
