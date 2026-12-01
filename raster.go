package main

import "math"

type RGB struct{ R, G, B float32 }

func hex(h uint32) RGB {
	return RGB{float32(h>>16&0xff) / 255, float32(h>>8&0xff) / 255, float32(h&0xff) / 255}
}

func (c RGB) Scale(k float32) RGB { return RGB{c.R * k, c.G * k, c.B * k} }

func (c RGB) Mix(d RGB, t float32) RGB {
	return RGB{c.R + (d.R-c.R)*t, c.G + (d.G-c.G)*t, c.B + (d.B-c.B)*t}
}

type Pt struct{ X, Y float64 }

func (a Pt) Add(b Pt) Pt              { return Pt{a.X + b.X, a.Y + b.Y} }
func (a Pt) Sub(b Pt) Pt              { return Pt{a.X - b.X, a.Y - b.Y} }
func (a Pt) Mul(k float64) Pt         { return Pt{a.X * k, a.Y * k} }
func (a Pt) Dot(b Pt) float64         { return a.X*b.X + a.Y*b.Y }
func (a Pt) Len() float64             { return math.Hypot(a.X, a.Y) }
func clamp(v, lo, hi float64) float64 { return max(lo, min(hi, v)) } // built-ins: math.Max/Min are slow in hot loops

func to8(v float32) byte {
	if v <= 0 {
		return 0
	}
	if v >= 1 {
		return 255
	}
	return byte(v*255 + 0.5)
}

// Canvas is a small software rasteriser with anti-aliased strokes, discs and
// rings. Pixels are premultiplied RGBA floats, so a canvas can be transparent
// (train sprites) or opaque (the map). Nothing here knows about terminals.
type Canvas struct {
	W, H int
	Pix  []float32
	cov  []float32 // scratch coverage buffer used by Stroke, made on its first use
}

func NewCanvas(w, h int) *Canvas {
	return &Canvas{W: w, H: h, Pix: make([]float32, w*h*4)}
}

func (c *Canvas) Fill(col RGB) {
	for i := 0; i < len(c.Pix); i += 4 {
		c.Pix[i], c.Pix[i+1], c.Pix[i+2], c.Pix[i+3] = col.R, col.G, col.B, 1
	}
}

func (c *Canvas) CopyFrom(o *Canvas) { copy(c.Pix, o.Pix) }

// put paints col over pixel (x, y) with opacity a.
func (c *Canvas) put(x, y int, col RGB, a float32) {
	i := (y*c.W + x) * 4
	ia := 1 - a
	c.Pix[i] = c.Pix[i]*ia + col.R*a
	c.Pix[i+1] = c.Pix[i+1]*ia + col.G*a
	c.Pix[i+2] = c.Pix[i+2]*ia + col.B*a
	c.Pix[i+3] = c.Pix[i+3]*ia + a
}

// Over paints canvas o on top of c.
func (c *Canvas) Over(o *Canvas) {
	for i := 0; i < len(c.Pix); i += 4 {
		a := o.Pix[i+3]
		if a == 0 {
			continue
		}
		ia := 1 - a
		c.Pix[i] = c.Pix[i]*ia + o.Pix[i]
		c.Pix[i+1] = c.Pix[i+1]*ia + o.Pix[i+1]
		c.Pix[i+2] = c.Pix[i+2]*ia + o.Pix[i+2]
		c.Pix[i+3] = c.Pix[i+3]*ia + a
	}
}

// Tint pulls every pixel's colour a fraction t of the way toward col,
// keeping its opacity (used to dim the demo behind the menu).
func (c *Canvas) Tint(col RGB, t float32) {
	for i := 0; i < len(c.Pix); i += 4 {
		a := c.Pix[i+3]
		c.Pix[i] += (col.R*a - c.Pix[i]) * t
		c.Pix[i+1] += (col.G*a - c.Pix[i+1]) * t
		c.Pix[i+2] += (col.B*a - c.Pix[i+2]) * t
	}
}

// Fade multiplies the whole canvas's opacity by a.
func (c *Canvas) Fade(a float32) {
	for i := range c.Pix {
		c.Pix[i] *= a
	}
}

// Blur runs a few box-blur passes over all four channels, which together
// look close to a Gaussian.
func (c *Canvas) Blur(radius, passes int) {
	if radius < 1 {
		return
	}
	tmp := make([]float32, len(c.Pix))
	for p := 0; p < passes; p++ {
		boxBlur(c.Pix, tmp, c.W, c.H, radius, 4, c.W*4, 4) // rows
		boxBlur(tmp, c.Pix, c.H, c.W, radius, c.W*4, 4, 4) // columns
	}
}

// BlurMask blurs a one-value-per-pixel mask the same way.
func BlurMask(m []float32, w, h, radius, passes int) {
	if radius < 1 {
		return
	}
	tmp := make([]float32, len(m))
	for p := 0; p < passes; p++ {
		boxBlur(m, tmp, w, h, radius, 1, w, 1)
		boxBlur(tmp, m, h, w, radius, w, 1, 1)
	}
}

func (c *Canvas) Clear() { clear(c.Pix) }

// Alpha returns a copy of the canvas's opacity, one value per pixel.
func (c *Canvas) Alpha() []float32 {
	a := make([]float32, c.W*c.H)
	for i := range a {
		a[i] = c.Pix[i*4+3]
	}
	return a
}

// boxBlur blurs n "lines" of length l. step moves along a line, stride moves
// between lines, so the same code does rows and columns; chans is how many
// values each pixel has.
func boxBlur(src, dst []float32, l, n, r, step, stride, chans int) {
	inv := 1 / float32(2*r+1)
	for line := 0; line < n; line++ {
		base := line * stride
		for ch := 0; ch < chans; ch++ {
			var sum float32
			for k := 0; k <= r && k < l; k++ {
				sum += src[base+k*step+ch]
			}
			for x := 0; x < l; x++ {
				dst[base+x*step+ch] = sum * inv
				if a := x + r + 1; a < l {
					sum += src[base+a*step+ch]
				}
				if b := x - r; b >= 0 {
					sum -= src[base+b*step+ch]
				}
			}
		}
	}
}

// RGB8 writes an opaque canvas as packed RGB bytes.
func (c *Canvas) RGB8(dst []byte) {
	for i, j := 0, 0; i < len(c.Pix); i, j = i+4, j+3 {
		dst[j], dst[j+1], dst[j+2] = to8(c.Pix[i]), to8(c.Pix[i+1]), to8(c.Pix[i+2])
	}
}

// RGBA8 writes straight (not premultiplied) RGBA bytes, as terminals expect.
func (c *Canvas) RGBA8(dst []byte) {
	for i := 0; i < len(c.Pix); i += 4 {
		a := c.Pix[i+3]
		if a > 0 {
			dst[i], dst[i+1], dst[i+2] = to8(c.Pix[i]/a), to8(c.Pix[i+1]/a), to8(c.Pix[i+2]/a)
		} else {
			dst[i], dst[i+1], dst[i+2] = 0, 0, 0
		}
		dst[i+3] = to8(a)
	}
}

type box struct{ x0, y0, x1, y1 int }

func (c *Canvas) clip(x0, y0, x1, y1 float64) box {
	b := box{int(math.Floor(x0)), int(math.Floor(y0)), int(math.Ceil(x1)), int(math.Ceil(y1))}
	b.x0, b.y0 = max(b.x0, 0), max(b.y0, 0)
	b.x1, b.y1 = min(b.x1, c.W-1), min(b.y1, c.H-1)
	return b
}

// Dash describes a dashed stroke in pixels. The zero value is a solid line.
type Dash struct{ On, Off float64 }

// Stroke draws a polyline with round joins and caps. Coverage is collected
// first (max per pixel) so overlapping segments don't double up at joints.
func (c *Canvas) Stroke(pts []Pt, width float64, col RGB, alpha float32, dash Dash) {
	if len(pts) < 2 {
		return
	}
	hw := width / 2
	minX, minY, maxX, maxY := pts[0].X, pts[0].Y, pts[0].X, pts[0].Y
	for _, p := range pts {
		minX, minY = math.Min(minX, p.X), math.Min(minY, p.Y)
		maxX, maxY = math.Max(maxX, p.X), math.Max(maxY, p.Y)
	}
	all := c.clip(minX-hw-1, minY-hw-1, maxX+hw+1, maxY+hw+1)
	if all.x1 < all.x0 || all.y1 < all.y0 {
		return
	}
	if c.cov == nil {
		c.cov = make([]float32, c.W*c.H)
	}
	run := 0.0
	for i := 0; i+1 < len(pts); i++ {
		a, b := pts[i], pts[i+1]
		d := b.Sub(a)
		segLen := d.Len()
		sb := c.clip(math.Min(a.X, b.X)-hw-1, math.Min(a.Y, b.Y)-hw-1, math.Max(a.X, b.X)+hw+1, math.Max(a.Y, b.Y)+hw+1)
		for y := sb.y0; y <= sb.y1; y++ {
			for x := sb.x0; x <= sb.x1; x++ {
				p := Pt{float64(x) + 0.5, float64(y) + 0.5}
				t := 0.0
				if segLen > 0 {
					t = clamp(p.Sub(a).Dot(d)/(segLen*segLen), 0, 1)
				}
				cv := clamp(hw+0.5-p.Sub(a.Add(d.Mul(t))).Len(), 0, 1)
				if cv <= 0 {
					continue
				}
				if dash.On > 0 && math.Mod(run+t*segLen, dash.On+dash.Off) > dash.On {
					continue
				}
				if idx := y*c.W + x; float32(cv) > c.cov[idx] {
					c.cov[idx] = float32(cv)
				}
			}
		}
		run += segLen
	}
	for y := all.y0; y <= all.y1; y++ {
		for x := all.x0; x <= all.x1; x++ {
			idx := y*c.W + x
			if cv := c.cov[idx]; cv > 0 {
				c.put(x, y, col, cv*alpha)
				c.cov[idx] = 0
			}
		}
	}
}

func (c *Canvas) Disc(cx, cy, r float64, col RGB, alpha float32) {
	b := c.clip(cx-r-1, cy-r-1, cx+r+1, cy+r+1)
	for y := b.y0; y <= b.y1; y++ {
		for x := b.x0; x <= b.x1; x++ {
			d := math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy)
			if cv := clamp(r+0.5-d, 0, 1); cv > 0 {
				c.put(x, y, col, float32(cv)*alpha)
			}
		}
	}
}

func (c *Canvas) Ring(cx, cy, r, w float64, col RGB, alpha float32) {
	o := r + w/2 + 1
	b := c.clip(cx-o, cy-o, cx+o, cy+o)
	for y := b.y0; y <= b.y1; y++ {
		for x := b.x0; x <= b.x1; x++ {
			d := math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy)
			if cv := clamp(w/2+0.5-math.Abs(d-r), 0, 1); cv > 0 {
				c.put(x, y, col, float32(cv)*alpha)
			}
		}
	}
}

// Blit paints canvas o on top of c with o's top-left corner at (x, y).
func (c *Canvas) Blit(o *Canvas, x, y int) { c.BlitAlpha(o, x, y, 1) }

// BlitAlpha is Blit with o faded to opacity f.
func (c *Canvas) BlitAlpha(o *Canvas, x, y int, f float32) {
	for oy := 0; oy < o.H; oy++ {
		cy := y + oy
		if cy < 0 || cy >= c.H {
			continue
		}
		for ox := 0; ox < o.W; ox++ {
			cx := x + ox
			if cx < 0 || cx >= c.W {
				continue
			}
			i, j := (cy*c.W+cx)*4, (oy*o.W+ox)*4
			a := o.Pix[j+3] * f
			if a == 0 {
				continue
			}
			ia := 1 - a
			c.Pix[i] = c.Pix[i]*ia + o.Pix[j]*f
			c.Pix[i+1] = c.Pix[i+1]*ia + o.Pix[j+1]*f
			c.Pix[i+2] = c.Pix[i+2]*ia + o.Pix[j+2]*f
			c.Pix[i+3] = c.Pix[i+3]*ia + a
		}
	}
}
