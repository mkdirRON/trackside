package main

import (
	"bufio"
	"fmt"
	"strings"
)

// Braille mode sends each frame as just the cells that changed since the
// last one. The frame is first written as usual (the map, then the labels,
// menu card and status box over it) into a pretend terminal (termGrid),
// which works out what each cell ends up showing. Only cells that differ
// from what's on screen are sent.
//
// Why: a terminal that shows output as it arrives (macOS Terminal has no
// synchronized updates) would otherwise show each frame half drawn: map
// dots where the menu card belongs until the card is drawn over them, the
// status box erased and then drawn again. That's flicker. Sent this way, a
// cell only ever changes to what it should show. It's also far less to
// send, as most of the map stays the same from one frame to the next.

// termDefault stands for the terminal's own default colour.
var termDefault = RGB{-1, -1, -1}

// textScreen is what a text-mode screen shows.
type textScreen struct {
	shown *termGrid // nil: unknown (the screen was just cleared), so the next frame is sent whole
	spare *termGrid // the one before, reused for the next frame rather than making another
}

// reset says the screen was cleared: the next frame is sent whole.
func (s *textScreen) reset() { s.shown = nil }

// send writes a frame (terminal output for a cols x rows screen) to w, as
// the cells that differ from what's on screen.
func (s *textScreen) send(w *bufio.Writer, frame []byte, cols, rows int) {
	next := s.spare
	if next == nil || next.cols != cols || next.rows != rows {
		next = newTermGrid(cols, rows, termDefault, termDefault)
	} else {
		*next = termGrid{cols: cols, rows: rows, cells: next.cells, fg: termDefault, bg: termDefault, defFG: termDefault, defBG: termDefault}
		next.erase(0, len(next.cells))
	}
	next.Write(frame)
	prev := s.shown
	if prev != nil && (prev.cols != cols || prev.rows != rows) {
		prev = nil
	}
	var style termCell
	styled := false
	atRow, atCol := -1, -1 // where the cursor is
	for i, c := range next.cells {
		if prev != nil && prev.cells[i] == c {
			continue
		}
		row, col := i/cols, i%cols
		if row != atRow || col != atCol {
			fmt.Fprintf(w, "\x1b[%d;%dH", row+1, col+1)
		}
		if !styled || c.fg != style.fg || c.bg != style.bg || c.bold != style.bold || c.italic != style.italic {
			w.WriteString(sgr(c))
			style, styled = c, true
		}
		w.WriteRune(c.r)
		atRow, atCol = row, col+1
	}
	w.WriteString("\x1b[0m")
	s.shown, s.spare = next, prev
}

// sgr is the escape sequence that sets a cell's look.
func sgr(c termCell) string {
	var b strings.Builder
	b.WriteString("\x1b[0")
	if c.bold {
		b.WriteString(";1")
	}
	if c.italic {
		b.WriteString(";3")
	}
	b.WriteString(colourSGR(c.fg, 38))
	b.WriteString(colourSGR(c.bg, 48))
	b.WriteString("m")
	return b.String()
}

// colourSGR sets the text (base 38) or background (base 48) colour.
func colourSGR(c RGB, base int) string {
	if c == termDefault {
		return fmt.Sprintf(";%d", base+1) // 39 or 49: the terminal's own
	}
	return fmt.Sprintf(";%d;2;%d;%d;%d", base, to8(c.R), to8(c.G), to8(c.B))
}
