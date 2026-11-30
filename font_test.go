package main

import (
	"image"
	"image/png"
	"math"
	"os"
	"testing"
)

func TestFontRenders(t *testing.T) {
	set := loadFont()
	if set == nil {
		t.Skip("Menlo isn't on this system")
	}
	if set.bold == nil || set.italic == nil {
		t.Error("Menlo's bold and italic should load too")
	}
	ty := NewType(set)

	// Sized to a terminal cell, every letter is exactly one cell wide.
	const cell = 15.0
	size := ty.EmForCell(cell)
	for _, s := range []string{"planner", "trackside-test", "M"} {
		for _, r := range []textRun{{text: s, size: size}, {text: s, size: size, bold: true}, {text: s, size: size, italic: true}} {
			if w, want := ty.Width(r), cell*float64(len(s)); math.Abs(w-want) > 0.5 {
				t.Errorf("%q (bold %v, italic %v) is %.1f px wide, want %.0f", s, r.bold, r.italic, w, want)
			}
		}
	}

	th := themes["day"]
	c := NewCanvas(520, 60)
	c.Fill(th.Paper)
	x := ty.Draw(c, 10, 40, textRun{text: "M", size: 26, col: th.Lines[0], bold: true}, 1)
	x = ty.Draw(c, x+12, 40, textRun{text: "trackside-test", size: size, col: th.Lines[0], italic: true, halo: 3, haloCol: white}, 1)
	ty.DrawRuns(c, x+12, 40, []textRun{{text: " · ", size: size, col: th.Faint}, {text: "needs approval", size: size, col: th.Alarm, bold: true}}, 1)
	dark, haloWhite := 0, 0
	for i := 0; i < len(c.Pix); i += 4 {
		if c.Pix[i+1] < 0.5 { // green: the sample text is red, blue and grey
			dark++
		}
		if c.Pix[i] > 0.99 && c.Pix[i+1] > 0.99 && c.Pix[i+2] > 0.99 {
			haloWhite++
		}
	}
	if dark < 200 {
		t.Errorf("only %d dark pixels: the text didn't draw", dark)
	}
	if haloWhite < 100 {
		t.Errorf("only %d halo pixels: the halo didn't draw", haloWhite)
	}
	if out := os.Getenv("TRACKSIDE_FONT_PNG"); out != "" {
		img := image.NewRGBA(image.Rect(0, 0, c.W, c.H))
		rgb := make([]byte, c.W*c.H*3)
		c.RGB8(rgb)
		for i, j := 0, 0; i < len(rgb); i, j = i+3, j+4 {
			img.Pix[j], img.Pix[j+1], img.Pix[j+2], img.Pix[j+3] = rgb[i], rgb[i+1], rgb[i+2], 255
		}
		fh, _ := os.Create(out)
		png.Encode(fh, img)
		fh.Close()
	}
}
