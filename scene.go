package main

import (
	"math"
	"sort"
)

// The scene is the part every renderer shares. It lives in "world" units
// (a 1000 x 600 map) and knows nothing about pixels, cells or terminals.

type Path struct {
	Pts []Pt
	Cum []float64 // distance along the path at each point
	Len float64
}

func NewPath(pts []Pt) *Path {
	p := &Path{Pts: pts, Cum: make([]float64, len(pts))}
	for i := 1; i < len(pts); i++ {
		p.Cum[i] = p.Cum[i-1] + pts[i].Sub(pts[i-1]).Len()
	}
	p.Len = p.Cum[len(pts)-1]
	return p
}

// At returns the point s units along the path and the direction it faces.
func (p *Path) At(s float64) (Pt, float64) {
	s = clamp(s, 0, p.Len)
	i := sort.SearchFloat64s(p.Cum, s)
	i = max(1, min(i, len(p.Pts)-1))
	a, b := p.Pts[i-1], p.Pts[i]
	seg := p.Cum[i] - p.Cum[i-1]
	t := 0.0
	if seg > 0 {
		t = (s - p.Cum[i-1]) / seg
	}
	d := b.Sub(a)
	return a.Add(d.Mul(t)), math.Atan2(d.Y, d.X)
}

// Sub returns the part of the path between distances s0 and s1.
func (p *Path) Sub(s0, s1 float64) []Pt {
	a, _ := p.At(s0)
	out := []Pt{a}
	for i, c := range p.Cum {
		if c > s0 && c < s1 {
			out = append(out, p.Pts[i])
		}
	}
	b, _ := p.At(s1)
	return append(out, b)
}

// Project finds the closest point on the path to q.
func (p *Path) Project(q Pt) (s, dist float64) {
	dist = math.Inf(1)
	for i := 1; i < len(p.Pts); i++ {
		a, b := p.Pts[i-1], p.Pts[i]
		d := b.Sub(a)
		l2 := d.Dot(d)
		t := 0.0
		if l2 > 0 {
			t = clamp(q.Sub(a).Dot(d)/l2, 0, 1)
		}
		if dd := q.Sub(a.Add(d.Mul(t))).Len(); dd < dist {
			dist, s = dd, p.Cum[i-1]+t*math.Sqrt(l2)
		}
	}
	return s, dist
}

// roundCorners swaps each sharp corner for a short curve.
func roundCorners(pts []Pt, r float64) []Pt {
	out := []Pt{pts[0]}
	for i := 1; i+1 < len(pts); i++ {
		a, v, b := pts[i-1], pts[i], pts[i+1]
		in, outv := v.Sub(a), b.Sub(v)
		rr := math.Min(r, math.Min(in.Len(), outv.Len())/2)
		p0 := v.Sub(in.Mul(rr / in.Len()))
		p1 := v.Add(outv.Mul(rr / outv.Len()))
		for k := 0; k <= 10; k++ {
			t := float64(k) / 10
			u := 1 - t
			out = append(out, p0.Mul(u*u).Add(v.Mul(2*u*t)).Add(p1.Mul(t*t)))
		}
	}
	return append(out, pts[len(pts)-1])
}

// Shape is a piece of geography: a thick rounded stroke (one repeated point
// makes a circle).
type Shape struct {
	Pts   []Pt
	Width float64
}

// Label sides: which side of a point its text goes. "t" above, "b" below,
// "l" left, "r" right; "tl", "tr", "bl", "br" for the diagonals; "t0" and
// "b0" above/below starting at the point (for line badges).

type Line struct {
	Badge     int
	Code      string // its marker letter, as on a real metro map (see lineCodes)
	Name      string
	Color     RGB // set from the theme
	Path      *Path
	Ext       *Path // track still being laid, drawn dashed; nil if none
	BadgeSide string
}

type Station struct {
	P           Pt
	Interchange bool
	Label       string
	Side        string // where the label sits, picked to stay clear of lines
	// Ordinary stations are drawn like on a real subway map: a short tick in
	// the line's colour, sticking out toward the label. Interchanges are
	// circles and have no tick.
	Line *Line // the line an ordinary station is on
	Tick Pt    // unit direction the tick points (toward the label)
}

// tight pulls the network toward the middle of the map, so lines run closer
// together like on a transit map. Uniform scaling keeps every 45° angle.
const tightness = 0.66

func tight(p Pt) Pt { return Pt{500 + (p.X-500)*tightness, 300 + (p.Y-300)*tightness} }

func tightAll(pts []Pt) []Pt {
	out := make([]Pt, len(pts))
	for i, p := range pts {
		out[i] = tight(p)
	}
	return out
}

// Train is one line's train. What it does follows its agent (see live.go):
// no agent, no train; resting, it waits at a platform with its lights off;
// working, it travels one station per step its agent takes.
type Train struct {
	Line         *Line
	S            float64    // distance along the line
	Dir          float64    // +1 or -1
	Speed        float64    // world units per second at full speed
	PulseHz      float64    // how often a pulse ripples out while working
	Stops        []float64  // where its stations are along the line
	StopStations []*Station // the station at each stop
	Agent        *Agent     // nil when the line has no agent

	Fill   float64 // 0 = lights off (resting) .. 1 = lit (working); eases between
	Burst  float64 // seconds left of a one-off ripple (waking, resting, reconnecting)
	at     int     // index of the stop it is at, or last left
	next   int     // index of the stop it is heading to
	moving bool
	phase  float64 // pulse progress; one ripple per whole number
}

// Held reports whether the train is waiting on a person's approval.
func (t *Train) Held() bool { return t.Agent != nil && t.Agent.State == stateHeld }

// Shown reports whether the train is on the map at all.
func (t *Train) Shown() bool { return t.Agent != nil && t.Agent.State != stateLost }

// Ripple is how far the current pulse has spread, 0..1, and whether one is
// showing: steadily while working or held, once when the train changes state.
func (t *Train) Ripple() (float64, bool) {
	switch {
	case !t.Shown():
		return 0, false
	case t.Burst > 0:
		return 1 - t.Burst/burstTime, true
	case t.Agent.State == stateWorking || t.Agent.State == stateHeld:
		return t.phase - math.Floor(t.phase), true
	}
	return 0, false
}

type Scene struct {
	Water, Parks []Shape
	River        []Pt    // the river's centre line, top to bottom (splits the street grids)
	Roads        []Shape // boulevards
	Piers        []Shape // jetties along the riverbanks
	ParkPaths    []Shape // winding paths inside parks
	Calm         bool    // reduced motion: no pulse ripples
	Lines        []*Line
	Stations     []*Station
	Trains       []*Train
	T            float64

	// Live state (live.go).
	Styles   int            // bumps whenever a line changes look (in service, suspended, free)
	lastLine map[string]int // agent key -> the line it last ran on, to return it there
	Overflow int            // agents that arrived when every line was taken
}

const riverWidth = 22

// lineCodes are the lines' marker letters, borrowed from Tokyo Metro, which
// marks each line with one letter in a ring of the line's colour. Each was
// picked to sit near that Tokyo line's colour in the day theme:
// M Marunouchi (red), N Namboku (emerald), Z Hanzōmon (purple),
// T Tōzai (sky blue), G Ginza (orange), C Chiyoda (green),
// F Fukutoshin (brown), H Hibiya (silver).
var lineCodes = []string{"M", "N", "Z", "T", "G", "C", "F", "H"}

func NewScene() *Scene {
	mk := func(badge int, name, badgeSide string, pts ...Pt) *Line {
		return &Line{Badge: badge, Code: lineCodes[(badge-1)%len(lineCodes)], Name: name, BadgeSide: badgeSide,
			Path: NewPath(roundCorners(tightAll(pts), 34*tightness))}
	}
	// Lines start and end far off the map, so they always run to the edges of
	// the window, like a map cropped from a bigger city.
	planner := mk(1, "Planner", "t0",
		Pt{-600, 120}, Pt{360, 120}, Pt{440, 200}, Pt{700, 200}, Pt{880, 380}, Pt{1600, 380})
	coder := mk(2, "Coder", "t0",
		Pt{-600, 460}, Pt{260, 460}, Pt{620, 100}, Pt{1600, 100})
	reviewer := mk(3, "Reviewer", "r",
		Pt{440, 760}, Pt{440, 560}, Pt{580, 560}, Pt{900, 240}, Pt{1600, 240})
	tester := mk(4, "Tester", "l",
		Pt{300, 1000}, Pt{300, 420})
	tester.Ext = NewPath(tightAll([]Pt{{300, 420}, {300, 250}}))
	// Four more agents, laid out the way a subway map fills a city: one runs
	// alongside Coder across the top, one cuts north–south through four
	// other lines, one runs along the bottom, and a short branch ends at a
	// terminus mid-map.
	researcher := mk(5, "Researcher", "t0",
		Pt{-600, -40}, Pt{560, -40}, Pt{660, 60}, Pt{1600, 60})
	deployer := mk(6, "Deployer", "t0",
		Pt{-600, 680}, Pt{620, 680}, Pt{720, 580}, Pt{1600, 580})
	analyst := mk(7, "Analyst", "r",
		Pt{1180, -400}, Pt{1180, 900})
	docs := mk(8, "Docs", "t0",
		Pt{-600, 290}, Pt{520, 290}, Pt{620, 390}, Pt{690, 390})

	sc := &Scene{Lines: []*Line{planner, coder, reviewer, tester, researcher, deployer, analyst, docs}}
	sc.River = roundCorners([]Pt{{800, -140}, {770, -20}, {730, 70}, {745, 170}, {690, 260}, {600, 330},
		{470, 385}, {340, 465}, {210, 560}, {150, 650}}, 60)
	sc.Water = []Shape{
		{Pts: []Pt{{-20, 660}, {90, 650}}, Width: 280}, // the bay
		{Pts: []Pt{{150, 700}, {150, 700}}, Width: 240},
		{Pts: sc.River, Width: riverWidth},
		{Pts: []Pt{{206, 42}, {224, 39}}, Width: 15}, // ponds in two of the parks
		{Pts: []Pt{{889, 76}, {889, 76}}, Width: 20},
	}
	sc.Parks = []Shape{
		{Pts: []Pt{{130, 40}, {240, 40}}, Width: 50},
		{Pts: []Pt{{540, 430}, {600, 430}}, Width: 50},
		{Pts: []Pt{{870, 470}, {950, 470}}, Width: 60},
		{Pts: []Pt{{880, 70}, {880, 70}}, Width: 70},
	}
	sc.ParkPaths = parkPaths(sc.Parks)
	sc.Piers = piers(NewPath(sc.River), riverWidth)
	ring := []Pt{}
	for a := 0.0; a <= 360; a += 6 { // a ring road, with one road leaving it southward
		r := a * math.Pi / 180
		ring = append(ring, Pt{700 + 100*math.Cos(r), 470 + 100*math.Sin(r)})
	}
	sc.Roads = []Shape{
		{Pts: roundCorners([]Pt{{-60, 262}, {200, 300}, {400, 300}, {560, 252}, {700, 230}, {800, 250},
			{900, 180}, {1080, 170}}, 70), Width: 1.3}, // crosstown, bridging the river
		{Pts: roundCorners([]Pt{{100, -40}, {120, 200}, {90, 400}, {105, 500}}, 70), Width: 1.3},
		{Pts: ring, Width: 1.3},
		{Pts: []Pt{{700, 570}, {690, 720}}, Width: 1.3},
	}
	sc.Stations = []*Station{
		{P: Pt{160, 120}, Label: "read brief", Side: "b"},
		{P: Pt{260, 120}, Label: "split tasks", Side: "b"},
		{P: Pt{620, 200}, Label: "plan v2", Side: "b"},
		{P: Pt{950, 380}, Label: "ship", Side: "b"},
		{P: Pt{520, 200}, Interchange: true, Label: "handoff", Side: "tl"},
		{P: Pt{140, 460}, Label: "auth handler", Side: "b"},
		{P: Pt{930, 100}, Label: "write api", Side: "b"},
		{P: Pt{1010, 100}, Label: "merge", Side: "b"},
		{P: Pt{300, 420}, Interchange: true, Label: "tests", Side: "br"},
		{P: Pt{500, 560}, Label: "lint", Side: "t"},
		{P: Pt{640, 500}, Label: "review notes", Side: "r"},
		{P: Pt{820, 320}, Interchange: true, Label: "review", Side: "r"},
		{P: Pt{950, 240}, Label: "done", Side: "t"},
		{P: Pt{300, 560}, Label: "go test", Side: "r"},

		{P: Pt{-150, -40}, Label: "search", Side: "b"}, // Researcher
		{P: Pt{100, -40}, Label: "read issues", Side: "b"},
		{P: Pt{350, -40}, Label: "sources", Side: "b"},
		{P: Pt{1000, 60}, Label: "summarize", Side: "t"},
		{P: Pt{1180, 60}, Interchange: true, Label: "datasets", Side: "tr"},

		{P: Pt{180, 680}, Label: "provision", Side: "t"}, // Deployer
		{P: Pt{300, 680}, Interchange: true, Label: "build", Side: "tl"},
		{P: Pt{440, 680}, Interchange: true, Label: "staging", Side: "tr"},
		{P: Pt{900, 580}, Label: "deploy", Side: "b"},
		{P: Pt{1180, 580}, Interchange: true, Label: "dashboards", Side: "tr"},

		{P: Pt{1180, 240}, Interchange: true, Label: "metrics", Side: "tr"}, // Analyst
		{P: Pt{1180, 380}, Interchange: true, Label: "report", Side: "tr"},
		{P: Pt{1180, 500}, Label: "analyze", Side: "r"},

		{P: Pt{-150, 290}, Label: "outline", Side: "b"}, // Docs
		{P: Pt{100, 290}, Label: "draft", Side: "b"},
		{P: Pt{430, 290}, Interchange: true, Label: "edit", Side: "tl"},
		{P: Pt{690, 390}, Label: "publish", Side: "r"},
	}
	sideDir := map[string]Pt{"t": {0, -1}, "b": {0, 1}, "l": {-1, 0}, "r": {1, 0},
		"tl": {-1, -1}, "tr": {1, -1}, "bl": {-1, 1}, "br": {1, 1}}
	for _, st := range sc.Stations {
		st.P = tight(st.P)
		if st.Interchange {
			continue
		}
		for _, ln := range sc.Lines {
			if s, d := ln.Path.Project(st.P); d < 3 {
				_, ang := ln.Path.At(s)
				n := Pt{-math.Sin(ang), math.Cos(ang)} // across the line
				if n.Dot(sideDir[st.Side]) < 0 {
					n = n.Mul(-1)
				}
				st.Line, st.Tick = ln, n
				break
			}
		}
	}
	for i, ln := range sc.Lines { // one train per line, waiting for an agent
		t := &Train{Line: ln, Dir: 1, Speed: 160, PulseHz: []float64{0.5, 1.6, 0.9, 1.0, 0.8, 0.6, 1.8, 0.5}[i%8]}
		// Trains only run between their line's first and last stations; the
		// track beyond runs off the map.
		type stop struct {
			s  float64
			st *Station
		}
		var stops []stop
		for _, st := range sc.Stations {
			if s, d := ln.Path.Project(st.P); d < 3 {
				stops = append(stops, stop{s, st})
			}
		}
		sort.Slice(stops, func(a, b int) bool { return stops[a].s < stops[b].s })
		for _, s := range stops {
			t.Stops, t.StopStations = append(t.Stops, s.s), append(t.StopStations, s.st)
		}
		t.S = t.Stops[0]
		sc.Trains = append(sc.Trains, t)
	}
	sc.lastLine = map[string]int{}
	return sc
}

// ClearLabels empties every station name, for the live map: stations get
// named after the steps the agents take as their trains arrive.
func (sc *Scene) ClearLabels() {
	for _, st := range sc.Stations {
		st.Label = ""
	}
}

// parkPaths lays a gently winding path down the middle of each park (or a
// loop, for a round one).
func parkPaths(parks []Shape) []Shape {
	var out []Shape
	for _, p := range parks {
		a, b := p.Pts[0], p.Pts[len(p.Pts)-1]
		r := p.Width / 2
		var pts []Pt
		if a == b {
			for t := 0.0; t <= 2*math.Pi+0.01; t += math.Pi / 12 {
				w := 0.55 + 0.08*math.Sin(3*t)
				pts = append(pts, Pt{a.X + r*w*math.Cos(t), a.Y + r*w*math.Sin(t)})
			}
		} else {
			d := b.Sub(a)
			n := Pt{-d.Y, d.X}.Mul(1 / d.Len())
			for t := -0.2; t <= 1.2; t += 0.05 {
				pts = append(pts, a.Add(d.Mul(t)).Add(n.Mul(r*0.35*math.Sin(t*2*math.Pi+0.6))))
			}
		}
		out = append(out, Shape{Pts: pts, Width: 0.7})
	}
	return out
}

// piers puts small jetties along one stretch of the river's west bank, in
// uneven clusters and lengths so they read as a waterfront, not a comb.
func piers(river *Path, width float64) []Shape {
	var out []Shape
	for s, i := 30.0, 0; s < river.Len-30; s, i = s+13, i+1 {
		p, ang := river.At(s)
		if p.Y < 150 || p.Y > 470 || i%7 > 3 { // groups of four, then a gap
			continue
		}
		h := math.Sin(float64(i)*12.9898) * 43758.5453
		length := 3 + 3*(h-math.Floor(h))      // 3..6, varying from pier to pier
		n := Pt{-math.Sin(ang), math.Cos(ang)} // points to the west bank
		base := p.Add(n.Mul(width/2 + 2))
		tip := p.Add(n.Mul(width/2 - length))
		out = append(out, Shape{Pts: []Pt{base, tip}, Width: 2.4})
	}
	return out
}
