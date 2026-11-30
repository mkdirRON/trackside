package main

import (
	"image"
	"image/png"
	"os"
	"testing"
)

func TestFontRenders(t *testing.T) {
	f := loadFont()
	if f == nil {
		t.Skip("Helvetica Neue Condensed Bold isn't on this system")
	}
	ty := NewType(f)
	th := themes["day"]
	c := NewCanvas(520, 60)
	c.Fill(th.Paper)
	x := ty.Draw(c, 10, 40, textRun{"M", 26, th.Lines[0], false}, 1)
	x = ty.Draw(c, x+12, 40, textRun{"trackside-test", 22, th.Faint, true}, 1)
	ty.DrawRuns(c, x+12, 40, []textRun{{" · ", 22, th.Faint, false}, {"needs approval", 22, th.Alarm, false}}, 1)
	if w := ty.Width(textRun{"trackside-test", 22, th.Faint, false}); w < 60 || w > 200 {
		t.Errorf("tag is %.0f px wide; expected a condensed face", w)
	}
	dark := 0
	for i := 0; i < len(c.Pix); i += 4 {
		if c.Pix[i] < 0.5 {
			dark++
		}
	}
	if dark < 200 {
		t.Errorf("only %d dark pixels: the text didn't draw", dark)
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
	for _, s := range []string{"·", "↑↓", "▸", "━", "─", "…"} {
		t.Logf("has %q: %v", s, ty.Has(s))
	}
}
