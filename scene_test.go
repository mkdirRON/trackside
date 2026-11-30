package main

import "testing"

// Every station must sit on dry land, with room for the glowing shoreline.
func TestStationsAreOnLand(t *testing.T) {
	sc := NewScene()
	const margin = 8 // world units between a station and the water's edge
	for _, st := range sc.Stations {
		for i, w := range sc.Water {
			if _, d := NewPath(w.Pts).Project(st.P); d < w.Width/2+margin {
				t.Errorf("station %q is %.0f from water shape %d (needs > %.0f)", st.Label, d, i, w.Width/2+margin)
			}
		}
	}
}

// The street grids are split by the river using one x per height, which only
// works if the river never flows back up.
func TestRiverFlowsDown(t *testing.T) {
	r := NewScene().River
	for i := 1; i < len(r); i++ {
		if r[i].Y < r[i-1].Y {
			t.Fatalf("river point %d goes up: %v -> %v", i, r[i-1], r[i])
		}
	}
}
