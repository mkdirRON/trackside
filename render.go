package main

import (
	"bufio"
	"fmt"
	"math"
)

type Theme struct {
	Paper, Water, Park             RGB     // land, water, parks (dark voids at night)
	StreetEdge, StreetMid          RGB     // street texture colour at the map's edge and in its middle
	StreetAlpha                    float32 // how strongly the streets show
	Road                           RGB     // boulevards: brighter than streets, quieter than agent lines
	Coast                          RGB     // the glowing shoreline
	Ink, StationFill, Label, Faint RGB
	Lines                          [8]RGB  // one per agent, in badge order
	Alarm                          RGB     // only ever used for "needs you" — never for a line
	Stripe                         RGB     // the light bands of a line waiting for approval
	Train                          RGB     // the trains' colour; unset means each line's own, darkened
	Glow                           float32 // bloom around the agent lines
	BaseAlpha                      float32 // how strongly shoreline, roads and park outlines show
	Tube                           bool    // a light core down each line, like a neon tube
}

// Two looks, switched with t. The base map is background; the agent lines
// are the only strong colour, and the alarm colour is never reused for a
// line. Glow is a faint softening at most — no neon.
//
//	day   — an off-white map with a quiet street grid and strong line
//	        colours (the default).
//	cyber — the same map in the cyberpunk palettes on deep blue, kept quiet.
var themes = map[string]Theme{
	"day": {
		Paper: hex(0xf6f5f1), Water: hex(0xe6eaeb), Park: hex(0xebeee9),
		StreetEdge: hex(0xe4e2e8), StreetMid: hex(0xdfdae6), StreetAlpha: 0.55, Road: hex(0xd6d2dc),
		Coast: hex(0xd5dadb), Ink: hex(0x323c48), StationFill: hex(0xffffff), Label: hex(0x1b2129),
		Faint: hex(0x4a5560),
		Lines: [8]RGB{
			hex(0x9b1c31), hex(0x0e7c86), hex(0x41208c), hex(0x1f5fa8),
			hex(0xc4570f), hex(0x148a4c), hex(0x9a2a8f), hex(0x57536a),
		}, Alarm: hex(0xce2c55), Stripe: hex(0xffffff), Train: hex(0x111318),
		Glow: 0.1, BaseAlpha: 1,
	},
	"cyber": {
		Paper: hex(0x121a2c), Water: hex(0x0f1727), Park: hex(0x0f1626),
		StreetEdge: hex(0x2f4a66), StreetMid: hex(0x53878b), StreetAlpha: 0.2, Road: hex(0x4a7a80),
		Coast: hex(0x3f5554), Ink: hex(0xe2dfe0), StationFill: hex(0x121a2c), Label: hex(0xf2f0f1),
		Faint: hex(0xc4c1c4),
		Lines: [8]RGB{
			hex(0xa0e6d8), hex(0xe2dfe0), hex(0x9c86d8), hex(0xe8b4c8),
			hex(0xe6c27a), hex(0x8cb8e8), hex(0xa8c98a), hex(0xe8a47a),
		}, Alarm: hex(0xce2c55), Stripe: hex(0x2c3650),
		Glow: 0.12, BaseAlpha: 0.3,
	},
}

var themeOrder = []string{"day", "cyber"}

func nextTheme(name string) string {
	for i, n := range themeOrder {
		if n == name {
			return themeOrder[(i+1)%len(themeOrder)]
		}
	}
	return themeOrder[0]
}

var white = RGB{1, 1, 1}

var alarm RGB // set by ApplyTheme

// ApplyTheme gives each line its colour for the current theme.
func (sc *Scene) ApplyTheme(th Theme) {
	for i, ln := range sc.Lines {
		ln.Color = th.Lines[i%len(th.Lines)]
	}
	alarm = th.Alarm
}

// Style holds sizes in world units, so the same scene can be drawn with
// real pixels or with braille dots.
type Style struct {
	Line                 float64
	Station, StationEdge float64
	Inter, InterEdge     float64
	TrainLen, TrainW     float64
	Streets, Filled      bool    // street-grid texture; filled stations
	InkTrains            bool    // draw trains in ink (braille: a train the line's colour would vanish)
	GlowW, GlowBlur      float64 // halo width and softness; 0 = no halo
	TickLen, TickW       float64 // station ticks: how far they stick out past the line, and how thick
}

var (
	pixelStyle = Style{
		Line: 3.2, Station: 3.5, StationEdge: 1.3, Inter: 5.2, InterEdge: 1.5,
		TrainLen: 17, TrainW: 7.5, Streets: true, Filled: true, GlowW: 6.5, GlowBlur: 3, TickLen: 3.4, TickW: 2.6,
	}
	brailleStyle = Style{
		Line: 5, Station: 4.4, StationEdge: 3, Inter: 7.5, InterEdge: 3.5,
		TrainLen: 14, TrainW: 8, InkTrains: true, TickLen: 5, TickW: 4,
	}
)

// TickTip is where a station's tick ends — its label sits right beyond it.
func (st Style) TickTip(s *Station) Pt { return s.P.Add(s.Tick.Mul(st.Line/2 + st.TickLen)) }

// View maps world units onto a canvas, keeping the map's shape and centring it.
type View struct{ K, OX, OY float64 }

func fitView(w, h int) View {
	k := math.Min(float64(w)/1000, float64(h)/600) * 0.97
	return View{K: k, OX: (float64(w) - 1000*k) / 2, OY: (float64(h) - 600*k) / 2}
}

// Visible is the part of the world the canvas shows (wider or taller than
// 1000 x 600 when the window's shape differs from the map's).
func (v View) Visible(w, h int) (x0, y0, x1, y1 float64) {
	return -v.OX / v.K, -v.OY / v.K, (float64(w) - v.OX) / v.K, (float64(h) - v.OY) / v.K
}

func (v View) P(p Pt) Pt { return Pt{v.OX + p.X*v.K, v.OY + p.Y*v.K} }

func (v View) Ps(ps []Pt) []Pt {
	out := make([]Pt, len(ps))
	for i, p := range ps {
		out[i] = v.P(p)
	}
	return out
}

// Renderer draws the scene in two layers: Map (everything that isn't an
// agent: land, streets, water, roads; opaque) and Ink (agent lines and
// stations; transparent). Neither changes while the program runs — only
// trains move.
type Renderer struct {
	W, H        int
	V           View
	St          Style
	Th          Theme
	Map, Ink    *Canvas // dropped (nil) once flat is made: pixel mode needs nothing else from them
	flat        []byte  // pixel mode: the map with its lines, as RGB bytes before dimming
	frame       *Canvas
	Span        map[*Line][2]float64  // the stretch of each line that's drawn
	Dim         float32               // 0..1: fade everything toward the background (menu screens)
	Styles      []string              // the line styles this map was drawn with
	sc          *Scene                // the scene it was drawn for: Span and the caches are keyed by its lines
	stripeCache map[*Line]*stripeGeom // striped lines, worked out when first needed
	litCache    map[*Line]*litLine    // lit lines, for braille and snapshots
}

// stationInUse reports whether a line that isn't free passes through s.
func (r *Renderer) stationInUse(sc *Scene, s *Station) bool {
	for i, ln := range sc.Lines {
		if i < len(r.Styles) && r.Styles[i] == "free" {
			continue
		}
		if _, d := ln.Path.Project(s.P); d < 3 {
			return true
		}
	}
	return false
}

// spans works out how much of each line to draw: everything that fits inside
// the window, stopping a little short of the edges.
func (r *Renderer) spans(sc *Scene) {
	x0, y0, x1, y1 := r.V.Visible(r.W, r.H)
	mx, my := (x1-x0)*0.025, (y1-y0)*0.04
	in := func(p Pt) bool { return p.X > x0+mx && p.X < x1-mx && p.Y > y0+my && p.Y < y1-my }
	r.Span = map[*Line][2]float64{}
	for _, ln := range sc.Lines {
		s0, s1 := 0.0, ln.Path.Len
		for s0 < s1 {
			if p, _ := ln.Path.At(s0); in(p) {
				break
			}
			s0++
		}
		for s1 > s0 {
			if p, _ := ln.Path.At(s1); in(p) {
				break
			}
			s1--
		}
		r.Span[ln] = [2]float64{s0, s1}
	}
}

// LinePts is the drawn part of a line, in canvas pixels.
func (r *Renderer) LinePts(ln *Line) []Pt {
	sp := r.Span[ln]
	return r.V.Ps(ln.Path.Sub(sp[0], sp[1]))
}

// LineStyles reads how each line should look right now. The renderer gets a
// copy, so a map can be redrawn in the background while agents keep moving.
func (sc *Scene) LineStyles() []string {
	out := make([]string, len(sc.Lines))
	for i := range sc.Lines {
		out[i] = sc.LineStyle(i)
	}
	return out
}

// NewRenderer draws the static map. styles says, per line, whether it is in
// service (an agent is on it: solid, and pale until the agent works),
// suspended (its agent disconnected: dashed, like a suspended service on a
// transit map) or free (no agent: a faint dashed "future line"). nil means
// every line is in service.
func NewRenderer(sc *Scene, w, h int, st Style, th Theme, styles []string) *Renderer {
	v := fitView(w, h)
	if st.InkTrains { // braille: a line thinner than a dot can fall between two rows of dots and vanish
		st.Line = math.Max(st.Line, 1.3/v.K)
		st.TickW = math.Max(st.TickW, 1.1/v.K)
	}
	r := &Renderer{W: w, H: h, V: v, St: st, Th: th, Map: NewCanvas(w, h), Ink: NewCanvas(w, h), Styles: styles, sc: sc}
	r.spans(sc)
	k := r.V.K
	style := func(i int) string {
		if i < 0 || i >= len(styles) {
			return "service"
		}
		return styles[i]
	}
	lineOf := map[*Line]int{}
	for i, ln := range sc.Lines {
		lineOf[ln] = i
	}
	stroke := func(c *Canvas, shapes []Shape, extra float64, col RGB, alpha float32) {
		for _, s := range shapes {
			c.Stroke(r.V.Ps(s.Pts), math.Max(1, k*(s.Width+extra)), col, alpha, Dash{})
		}
	}
	r.Map.Fill(th.Paper)
	tmp := NewCanvas(w, h)

	// Parks: dark voids with a faint rim and a few winding paths.
	stroke(r.Map, sc.Parks, 2, th.StreetMid.Mix(th.Paper, 0.6), th.BaseAlpha)
	stroke(r.Map, sc.Parks, 0, th.Park, 1)
	stroke(r.Map, sc.ParkPaths, 0, th.StreetMid.Mix(th.Park, 0.6), th.BaseAlpha)

	// Streets: the texture. A dim grid that stops at water and parks.
	if st.Streets {
		stroke(tmp, sc.Water, 4, white, 1)
		stroke(tmp, sc.Parks, 4, white, 1)
		blocked := tmp.Alpha()
		tmp.Clear()
		r.streets(tmp, sc, blocked, th)
		tmp.Fade(th.StreetAlpha)
		r.Map.Over(tmp)
	}

	// Water with piers, then a bright shoreline traced around both: blur the
	// outline of the water a little and light up where it's half in, half out.
	stroke(r.Map, sc.Water, 0, th.Water, 1)
	stroke(r.Map, sc.Piers, 0, th.Paper, 1)
	tmp.Clear()
	stroke(tmp, sc.Water, 0, white, 1)
	wm := tmp.Alpha()
	tmp.Clear()
	stroke(tmp, sc.Piers, 0, white, 1)
	for i, p := range tmp.Alpha() {
		wm[i] *= 1 - p
	}
	BlurMask(wm, w, h, max(1, int(k*0.4)), 1)
	tmp.Clear()
	for i, b := range wm {
		if e := 4 * b * (1 - b); e > 0.02 {
			e = min(1, e*1.3) * th.BaseAlpha
			j := i * 4
			tmp.Pix[j], tmp.Pix[j+1], tmp.Pix[j+2], tmp.Pix[j+3] = th.Coast.R*e, th.Coast.G*e, th.Coast.B*e, e
		}
	}

	// (The base map had a bloom too, but it changed no colour by more than
	// 1/255 and was most of the time a map took to draw.)
	r.Map.Over(tmp)
	stroke(r.Map, sc.Roads, 0, th.Road, 0.6*th.BaseAlpha) // boulevards cross the river as bridges

	// Agent lines: pale while their agents rest. A working agent's line is
	// lit on top of its pale one, in full colour.
	for i, ln := range sc.Lines {
		r.drawLine(r.Ink, ln, style(i), r.lineColor(sc, i, style(i)), Pt{})
	}
	for _, s := range sc.Stations {
		if !s.Interchange && s.Line != nil { // subway-map tick in the line's colour
			i := lineOf[s.Line]
			r.drawTick(r.Ink, s, r.lineColor(sc, i, style(i)), Pt{})
			continue
		}
		r.drawCircle(r.Ink, s, r.stationInUse(sc, s), Pt{})
	}
	return r
}

// Street grids: west of the river the blocks run along it (long and thin);
// east of it they sit nearly square to the map. Every fourth avenue is a
// slightly brighter main avenue.
type grid struct{ angle, aveGap, streetGap float64 } // degrees; spacing in world units

var westGrid, eastGrid = grid{144, 22, 8}, grid{8, 20, 10}

// riverX is where the river's centre line crosses height y. The river only
// ever flows downward, so one x per y is enough to tell west from east.
func riverX(pts []Pt, y float64) float64 {
	if y <= pts[0].Y {
		return pts[0].X
	}
	for i := 1; i < len(pts); i++ {
		if y <= pts[i].Y {
			a, b := pts[i-1], pts[i]
			return a.X + (y-a.Y)/(b.Y-a.Y)*(b.X-a.X)
		}
	}
	return pts[len(pts)-1].X
}

// density varies how bright the streets are from neighbourhood to
// neighbourhood, so the grid doesn't look stamped out. 0.45..1, smooth.
func density(x, y float64) float64 {
	n := math.Sin(x*0.021+1.3)*math.Cos(y*0.017-0.4) + 0.6*math.Sin((x+y)*0.013+2.1) + 0.4*math.Cos((x-y)*0.031)
	return 0.45 + 0.55*clamp(n/4+0.5, 0, 1)
}

// streets paints the grid texture into c one pixel at a time: turn the pixel
// into grid coordinates and measure how far it is from the nearest avenue
// and street. blocked (water, parks) is 1 where no streets may go.
func (r *Renderer) streets(c *Canvas, sc *Scene, blocked []float32, th Theme) {
	k := r.V.K
	hw := math.Max(0.45, k*0.22) // half a street's width, in pixels
	type frame struct{ cos, sin, ave, street float64 }
	mk := func(g grid) frame {
		a := g.angle * math.Pi / 180
		return frame{math.Cos(a), math.Sin(a), g.aveGap, g.streetGap}
	}
	west, east := mk(westGrid), mk(eastGrid)
	near := func(v, gap, half float64) float64 { // coverage of the nearest line at spacing gap
		m := v / gap
		return clamp(half+0.5-math.Abs(m-math.Round(m))*gap*k, 0, 1)
	}
	for y := 0; y < r.H; y++ {
		wy := (float64(y) + 0.5 - r.V.OY) / k
		rx := riverX(sc.River, wy)
		for x := 0; x < r.W; x++ {
			i := y*r.W + x
			if blocked[i] >= 1 {
				continue
			}
			wx := (float64(x) + 0.5 - r.V.OX) / k
			f := east
			if wx < rx {
				f = west
			}
			u := wx*f.cos + wy*f.sin  // along the avenues
			v := -wx*f.sin + wy*f.cos // across them
			a := max(near(v, f.ave*4, hw*1.7), 0.75*near(v, f.ave, hw), 0.42*near(u, f.street, hw))
			if a <= 0 { // most pixels: no street, so skip the costly part
				continue
			}
			a *= density(wx, wy) * float64(1-blocked[i])
			g := clamp(1-math.Hypot(wx-520, wy-320)/620, 0, 1)
			col, fa := th.StreetEdge.Mix(th.StreetMid, float32(g)), float32(a)
			j := i * 4
			c.Pix[j], c.Pix[j+1], c.Pix[j+2], c.Pix[j+3] = col.R*fa, col.G*fa, col.B*fa, fa
		}
	}
}

// FlatRGB8 writes the static picture (map with lines on top) as RGB bytes,
// dimmed. The first call keeps the picture as bytes and drops the float
// canvases, which are six times the size: pixel mode needs nothing else
// from them. (Braille and snapshots never call it.)
func (r *Renderer) FlatRGB8(dst []byte) {
	if r.flat == nil {
		r.flat = make([]byte, r.W*r.H*3)
		m, o := r.Map.Pix, r.Ink.Pix
		for i, j := 0, 0; i < len(m); i, j = i+4, j+3 {
			ia := 1 - o[i+3]
			r.flat[j], r.flat[j+1], r.flat[j+2] = to8(m[i]*ia+o[i]), to8(m[i+1]*ia+o[i+1]), to8(m[i+2]*ia+o[i+2])
		}
		r.Map, r.Ink = nil, nil
	}
	p, d := r.Th.Paper, r.Dim
	paper := [3]float32{p.R * 255, p.G * 255, p.B * 255}
	for j, v := range r.flat {
		f := float32(v)
		dst[j] = byte(f + (paper[j%3]-f)*d + 0.5)
	}
}

// drawBody paints a train: a rounded car with a thin land-coloured edge so
// it stands out from the line it rides on. fill is its lights: 1 is a solid
// car with a row of lit windows (working), 0 a hollow outline (resting),
// with steps between for the fade. On the light map trains are black, on
// the dark one each takes its line's colour.
func (r *Renderer) drawBody(c *Canvas, p Pt, ang float64, col RGB, fill float64) {
	k, st := r.V.K, r.St
	dir := Pt{math.Cos(ang), math.Sin(ang)}
	d := dir.Mul(k * (st.TrainLen - st.TrainW) / 2)
	seg := []Pt{p.Sub(d), p.Add(d)}
	if st.InkTrains { // braille: too small for an outline; a resting train is a smaller dot
		c.Stroke(seg, k*st.TrainW*(0.55+0.45*fill), r.Th.Ink, 1, Dash{})
		return
	}
	body := col.Scale(0.8)
	switch {
	case r.Th.Train != (RGB{}):
		body = r.Th.Train
	case r.Th.Tube:
		body = col.Mix(white, 0.55)
	}
	c.Stroke(seg, k*(st.TrainW+1.6), r.Th.Paper, 1, Dash{})
	c.Stroke(seg, k*st.TrainW, body, 1, Dash{})
	if fill < 1 { // lights off: hollow it out, leaving an outline
		c.Stroke(seg, k*(st.TrainW-2.4), r.Th.Paper.Mix(body, float32(fill)), 1, Dash{})
	}
	if fill > 0 { // lights on: three windows along the car
		pane := dir.Mul(k * st.TrainLen * 0.03)
		span := k * (st.TrainLen - st.TrainW)
		for i := -1; i <= 1; i++ {
			q := p.Add(dir.Mul(float64(i) * span / 2))
			c.Stroke([]Pt{q.Sub(pane), q.Add(pane)}, k*st.TrainW*0.3, r.Th.Paper, float32(fill), Dash{})
		}
	}
}

// drawRipple paints one pulse: a ring that grows and fades. t is 0..1.
func (r *Renderer) drawRipple(c *Canvas, p Pt, t float64, col RGB) {
	k := r.V.K
	c.Ring(p.X, p.Y, k*(r.St.TrainLen/2+11*t), math.Max(1, k*1.1), col, float32(0.7*(1-t)))
}

func rippleColor(t *Train) RGB {
	if t.Held() {
		return alarm
	}
	return t.Line.Color
}

// rippleFor is the ripple to show for a train, if any. In -calm mode only a
// held train shows one, and it stands still: a steady red ring.
func rippleFor(sc *Scene, t *Train) (float64, bool) {
	if sc.Calm {
		return 0.35, t.Held()
	}
	return t.Ripple()
}

// MarkerSprite is a line's marker, Tokyo Metro style: a ring in the line's
// colour around a light disc, d pixels across. The line's letter is written
// over it as terminal text, so it stays sharp.
func (r *Renderer) MarkerSprite(col RGB, d int) *Canvas {
	c := NewCanvas(d, d)
	drawMarkerRing(c, float64(d)/2, float64(d)/2, float64(d), col, r.Th.StationFill)
	c.Tint(r.Th.Paper, r.Dim)
	return c
}

// fillLevels is how many steps the lights take to fade on or off.
const fillLevels = 4

func fillLevel(fill float64) int {
	return int(math.Round(clamp(fill, 0, 1) * (fillLevels - 1)))
}

// Composite draws a full frame into one canvas (snapshots and braille).
func (r *Renderer) Composite(sc *Scene, withMap bool) *Canvas {
	if r.frame == nil {
		r.frame = NewCanvas(r.W, r.H)
	}
	c := r.frame
	if withMap {
		c.CopyFrom(r.Map)
		c.Over(r.Ink)
	} else {
		c.CopyFrom(r.Ink)
	}
	for i, t := range sc.Trains { // working agents' lines, lit over their pale ones
		if lv := litLevel(t); lv > 0 {
			l := r.lit(sc, i)
			c.BlitAlpha(l.c, l.x0, l.y0, float32(lv)/(fillLevels-1))
		}
	}
	for _, t := range sc.Trains { // candy-cane stripes on lines waiting for approval
		if t.Shown() && t.Held() {
			g := r.stripes(sc, t.Line)
			paintStripes(c, g.px, 0, 0, g.period, stripePhase(sc), t.Line.Color, r.stripeLight())
		}
	}
	for _, t := range sc.Trains {
		if !t.Shown() {
			continue
		}
		pos, ang := t.Line.Path.At(t.S)
		p := r.V.P(pos)
		if rp, ok := rippleFor(sc, t); ok {
			r.drawRipple(c, p, rp, rippleColor(t))
		}
		r.drawBody(c, p, ang, t.Line.Color, float64(fillLevel(t.Fill))/(fillLevels-1))
	}
	return c
}

// --- Sprites: the pixel renderer pre-draws every train image once, then each
// frame just moves them. That keeps the map at full screen resolution.

const (
	angleSteps   = 16
	rippleFrames = 12
)

func (r *Renderer) BodySize() int   { return int(math.Ceil(r.V.K*(r.St.TrainLen+10))) + 4 }
func (r *Renderer) RippleSize() int { return int(math.Ceil(r.V.K*2*(r.St.TrainLen/2+11+2))) + 4 }

// BodySprite is a train facing angle step `step`, with its lights at level
// `level` (0 = off .. fillLevels-1 = on).
func (r *Renderer) BodySprite(col RGB, step, level int) *Canvas {
	s := r.BodySize()
	c := NewCanvas(s, s)
	mid := Pt{float64(s) / 2, float64(s) / 2}
	fill := float64(level) / (fillLevels - 1)
	if r.St.GlowW > 0 && r.Th.Glow > 0 && fill > 0 { // soft halo, only with the lights on
		c.Disc(mid.X, mid.Y, r.V.K*5, col, 1)
		c.Blur(max(1, int(r.V.K*2.5)), 3)
		c.Fade(min(1, r.Th.Glow*1.4) * float32(fill))
	}
	r.drawBody(c, mid, float64(step)*2*math.Pi/angleSteps, col, fill)
	c.Tint(r.Th.Paper, r.Dim)
	return c
}

func (r *Renderer) RippleSprite(col RGB, frame int) *Canvas {
	s := r.RippleSize()
	c := NewCanvas(s, s)
	r.drawRipple(c, Pt{float64(s) / 2, float64(s) / 2}, float64(frame)/rippleFrames, col)
	c.Tint(r.Th.Paper, r.Dim)
	return c
}

func angleStep(ang float64) int {
	return ((int(math.Round(ang/(2*math.Pi/angleSteps))) % angleSteps) + angleSteps) % angleSteps
}

// Braille dot bits for a 2-wide, 4-tall cell, indexed [row][col].
var brailleBit = [4][2]int{{0x01, 0x08}, {0x02, 0x10}, {0x04, 0x20}, {0x40, 0x80}}

// Braille draws the frame as text: each cell is 2x4 dots in one colour over
// a background taken from the map (so water shows as darker cells).
// newlines=true is for snapshots to a file.
func (r *Renderer) Braille(w *bufio.Writer, sc *Scene, cols, rows int, newlines bool) {
	ink := r.Composite(sc, false)
	var lastFG, lastBG [3]byte
	first := true
	for cy := 0; cy < rows; cy++ {
		if newlines {
			if cy > 0 {
				w.WriteString("\x1b[0m\n")
				first = true
			}
		} else {
			fmt.Fprintf(w, "\x1b[%d;1H", cy+1)
		}
		for cx := 0; cx < cols; cx++ {
			bits, best, n := 0, float32(0), float32(0)
			var fg, bg RGB
			for dy := 0; dy < 4; dy++ {
				for dx := 0; dx < 2; dx++ {
					x, y := cx*2+dx, cy*4+dy
					if x >= r.W || y >= r.H {
						continue
					}
					i := (y*r.W + x) * 4
					if a := ink.Pix[i+3]; a > 0 {
						if a > 0.45 {
							bits |= brailleBit[dy][dx]
						}
						if a > best {
							best, fg = a, RGB{ink.Pix[i] / a, ink.Pix[i+1] / a, ink.Pix[i+2] / a}
						}
					}
					bg.R, bg.G, bg.B, n = bg.R+r.Map.Pix[i], bg.G+r.Map.Pix[i+1], bg.B+r.Map.Pix[i+2], n+1
				}
			}
			if n > 0 {
				bg = bg.Scale(1 / n)
			}
			fg, bg = fg.Mix(r.Th.Paper, r.Dim), bg.Mix(r.Th.Paper, r.Dim)
			f := [3]byte{to8(fg.R), to8(fg.G), to8(fg.B)}
			b := [3]byte{to8(bg.R), to8(bg.G), to8(bg.B)}
			if first || b != lastBG {
				fmt.Fprintf(w, "\x1b[48;2;%d;%d;%dm", b[0], b[1], b[2])
				lastBG = b
			}
			if bits == 0 {
				w.WriteByte(' ')
			} else {
				if first || f != lastFG {
					fmt.Fprintf(w, "\x1b[38;2;%d;%d;%dm", f[0], f[1], f[2])
					lastFG = f
				}
				w.WriteRune(rune(0x2800 + bits))
			}
			first = false
		}
	}
	w.WriteString("\x1b[0m")
}

// drawMarkerRing paints a line's marker ring, d pixels across, centred on
// (cx, cy): a ring in the line's colour around a light disc.
func drawMarkerRing(c *Canvas, cx, cy, d float64, col, fill RGB) {
	m := d / 2
	c.Disc(cx, cy, m-0.5, fill, 1)
	w := math.Max(1.5, d*0.13)
	c.Ring(cx, cy, m-0.5-w/2, w, col, 1)
}

// Line colours. A resting agent's line is solid but pale; a working one is
// lit in full colour on top (see lit.go). Disconnected lines are paler still,
// and dashed; free lines are faint.
const (
	restPale      = 0.45
	suspendedPale = 0.62
	freePale      = 0.78
)

// lineColor is line i's colour when drawn in a style: "service" (resting),
// "lit" (working), "suspended" or "free".
func (r *Renderer) lineColor(sc *Scene, i int, style string) RGB {
	c := sc.Lines[i].Color
	switch style {
	case "lit":
		return c
	case "suspended":
		return c.Mix(r.Th.Paper, suspendedPale)
	case "free":
		return c.Mix(r.Th.Paper, freePale)
	}
	return c.Mix(r.Th.Paper, restPale)
}

// shifted is pts moved by -off: canvas pixels for a canvas whose top-left
// corner sits at off on the map.
func shifted(pts []Pt, off Pt) []Pt {
	out := make([]Pt, len(pts))
	for i, p := range pts {
		out[i] = p.Sub(off)
	}
	return out
}

// drawLine draws one agent line (its track, extension and terminus bars, not
// its stations) into c, whose top-left corner sits at off on the map.
func (r *Renderer) drawLine(c *Canvas, ln *Line, style string, col RGB, off Pt) {
	k, st := r.V.K, r.St
	pts := shifted(r.LinePts(ln), off)
	switch style {
	case "service", "lit":
		c.Stroke(pts, k*st.Line, col, 1, Dash{})
		if r.Th.Tube && st.GlowW > 0 {
			c.Stroke(pts, math.Max(1, k*st.Line*0.35), col.Mix(white, 0.6), 0.7, Dash{})
		}
		if ln.Ext != nil {
			c.Stroke(shifted(r.V.Ps(ln.Ext.Pts), off), k*st.Line*0.6, col.Mix(r.Th.Paper, 0.4), 1, Dash{On: k * 6, Off: k * 5})
		}
	case "suspended":
		c.Stroke(pts, k*st.Line, col, 1, Dash{On: k * 5, Off: k * 4})
	default: // free
		c.Stroke(pts, math.Max(1, k*st.Line*0.6), col, 1, Dash{On: k * 3, Off: k * 5})
	}
	for _, s := range r.Span[ln] { // terminus bars where the line ends
		p, ang := ln.Path.At(s)
		q := r.V.P(p).Sub(off)
		d := Pt{-math.Sin(ang), math.Cos(ang)}.Mul(k * (st.Line + 5) / 2)
		c.Stroke([]Pt{q.Sub(d), q.Add(d)}, k*math.Max(1.6, st.Line*0.55), col, 1, Dash{})
	}
}

// drawTick draws a station's subway-map tick.
func (r *Renderer) drawTick(c *Canvas, s *Station, col RGB, off Pt) {
	k := r.V.K
	c.Stroke([]Pt{r.V.P(s.P).Sub(off), r.V.P(r.St.TickTip(s)).Sub(off)}, k*r.St.TickW, col, 1, Dash{})
}

// drawCircle draws a station circle (an interchange, or a station of no
// single line). inUse is false when only free lines pass: then it's faint.
func (r *Renderer) drawCircle(c *Canvas, s *Station, inUse bool, off Pt) {
	k, st := r.V.K, r.St
	p := r.V.P(s.P).Sub(off)
	rad, edge := st.Station, st.StationEdge
	if s.Interchange {
		rad, edge = st.Inter, st.InterEdge
	}
	ring := r.Th.Ink
	if !inUse {
		ring = r.Th.Ink.Mix(r.Th.Paper, 0.75)
	}
	if st.Filled {
		c.Disc(p.X, p.Y, k*rad, r.Th.StationFill, 1)
	}
	c.Ring(p.X, p.Y, k*rad, k*edge, ring, 1)
}
