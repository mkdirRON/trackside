package main

import (
	"bufio"
	"io"
	"testing"
	"time"
)

// Lit lines are drawn in the background while frames go on (run with -race
// to check they share nothing they shouldn't), and every working agent's
// line ends up lit.
func TestLitLinesInBackground(t *testing.T) {
	sc := NewScene()
	th := themes["day"]
	sc.ApplyTheme(th)
	r := NewRenderer(sc, 800, 480, pixelStyle, th, sc.LineStyles())
	a := &App{sc: sc, demo: sc, r: r, k: &kitty{inline: true, placed: map[int]int{}},
		cellW: 8, cellH: 16, cols: 100, rows: 30, mapRows: 26, litReady: make(chan litImages, 64)}
	w := bufio.NewWriter(io.Discard)
	d := NewDemo()
	for _, e := range d.Tick(0) {
		sc.Apply(e)
	}
	working := 7 // the demo starts with Docs at rest
	deadline := time.Now().Add(10 * time.Second)
	for len(a.litSets) < working && time.Now().Before(deadline) {
		sc.Update(1.0 / 60)
		r.Composite(sc, true) // a frame in the meantime
		if err := a.drawLitLines(w); err != nil {
			t.Fatal(err)
		}
		select {
		case li := <-a.litReady:
			if err := a.gotLit(w, li); err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Millisecond):
		}
	}
	if len(a.litSets) != working {
		t.Fatalf("%d lines lit, want %d", len(a.litSets), working)
	}
	if a.litSets[7] != nil {
		t.Error("Docs is resting, so its line shouldn't be lit")
	}
	// A layout in the meantime makes anything still on its way stale.
	a.litGen++
	if err := a.gotLit(w, makeLitImages(r, sc, 7, sc.Lines[7].Color, 0, a.litGen-1)); err != nil || a.litSets[7] != nil {
		t.Error("a lit line from before a layout should be dropped")
	}
}
