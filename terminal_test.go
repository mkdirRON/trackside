package main

import (
	"bufio"
	"bytes"
	"fmt"
	"regexp"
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

// In pixel mode, every image placed on screen was sent to the terminal since
// it last deleted them all. Train and ripple pictures are made only when
// first needed, and a relayout may reuse the map, so this guards against a
// train placed without its picture: through frames, a menu relayout (only
// the dimming changes, the map is reused), a theme switch, and a switch to
// another scene in the same state (which must not reuse the map).
func TestPixelModePlacesOnlyImagesItSent(t *testing.T) {
	isolateHome(t)
	live, demo := demoAt(5), demoAt(5)
	a := &App{sc: demo, live: live, demo: demo, script: NewDemo(), screen: screenMap, mode: "pixel", theme: "cyber", canPixel: true,
		k: &kitty{inline: true, placed: map[int]int{}}, rebuilt: make(chan *Renderer, 1), litReady: make(chan litImages, 64),
		cellW: 8, cellH: 17, textSig: map[int]string{}}
	var out bytes.Buffer
	w := bufio.NewWriter(&out)
	layout := func() {
		t.Helper()
		if err := a.layout(w); err != nil {
			t.Fatal(err)
		}
	}
	frames := func(n int) {
		t.Helper()
		for i := 0; i < n; i++ {
			for _, e := range a.script.Tick(0.1) {
				demo.Apply(e)
			}
			demo.Update(0.1)
			if err := a.draw(w); err != nil {
				t.Fatal(err)
			}
			select {
			case li := <-a.litReady:
				a.gotLit(w, li)
			default:
			}
		}
	}
	layout()
	frames(60)
	before := a.r
	a.screen = screenMenu
	layout()
	if a.r != before {
		t.Error("a relayout that only changes the dimming should reuse the map")
	}
	frames(20)
	a.theme = "day"
	layout()
	frames(20)
	a.screen, a.sc = screenMap, live // the same state, but another scene's lines
	layout()
	if a.r.sc != live {
		t.Error("the map of one scene was reused for another")
	}
	frames(20)
	a.handleKey("c") // the Conductor's drawer, over the pixel map
	a.chat.lines = []chatLine{{"you", "who needs approval?"}, {"conductor", "Z reviewer is waiting for you."}}
	if !a.chat.open {
		t.Fatal("c should open the drawer on the live map")
	}
	frames(10)
	a.handleKey("esc")
	frames(5)
	w.Flush()
	if !strings.Contains(out.String(), "Z reviewer is waiting for you.") {
		t.Error("the drawer wasn't drawn in pixel mode")
	}

	cmd := regexp.MustCompile(`\x1b_G([^;\x1b]*)`)
	sent, placed := map[string]bool{}, 0
	for _, m := range cmd.FindAllStringSubmatch(out.String(), -1) {
		kv := map[string]string{}
		for _, p := range strings.Split(m[1], ",") {
			if k, v, ok := strings.Cut(p, "="); ok {
				kv[k] = v
			}
		}
		switch {
		case kv["a"] == "d" && kv["d"] == "A":
			sent = map[string]bool{}
		case kv["a"] == "t":
			sent[kv["i"]] = true
		case kv["a"] == "p":
			placed++
			if !sent[kv["i"]] {
				t.Fatalf("image %s was placed but never sent", kv["i"])
			}
		}
	}
	if placed < 100 {
		t.Errorf("only %d placements: the test didn't exercise much", placed)
	}
}
