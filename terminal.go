package main

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"fmt"
	"math"
	"os"
	"regexp"
	"strconv"
	"time"
)

// Kitty graphics protocol (supported by Ghostty, Kitty and mostly WezTerm).
// Spec: https://sw.kovidgoyal.net/kitty/graphics-protocol/
//
// Images are uploaded once, then "placed" by id. Moving a train is just a
// new placement — a few dozen bytes — so frames are nearly free.

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func writeTemp(data []byte) (string, error) {
	// The name must contain "tty-graphics-protocol" and live in a temp
	// directory, or the terminal refuses to read (and delete) it.
	f, err := os.CreateTemp("", "tty-graphics-protocol-*.img")
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return "", err
	}
	return f.Name(), nil
}

var da1Reply = regexp.MustCompile(`\x1b\[\?[0-9;]*c`)

// detectGraphics asks the terminal whether it understands Kitty graphics,
// both through temp files and inline, then "\x1b[c", a question every
// terminal answers. Ghostty can answer that last question before the image
// ones (it handles images separately), so after its answer we wait a moment
// more for theirs instead of stopping straight away: stopping early started
// Trackside in braille now and then for no visible reason.
func detectGraphics(w *bufio.Writer, in <-chan []byte) (inline, file, answered bool) {
	path, err := writeTemp([]byte{0, 0, 0})
	if err == nil {
		fmt.Fprintf(w, "\x1b_Gi=31,s=1,v=1,a=q,t=t,f=24;%s\x1b\\", b64(path))
		defer os.Remove(path)
	}
	fmt.Fprintf(w, "\x1b_Gi=32,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\")
	w.WriteString("\x1b[c")
	w.Flush()

	var got []byte
	replied := func(id string) bool { return bytes.Contains(got, []byte("_Gi="+id+";")) }
	deadline := time.After(2 * time.Second)
	var grace <-chan time.Time
wait:
	for {
		select {
		case b, ok := <-in:
			if !ok {
				break wait
			}
			got = append(got, b...)
			if !answered && da1Reply.Match(got) {
				answered = true
				grace = time.After(400 * time.Millisecond)
			}
			if answered && replied("31") && replied("32") {
				break wait
			}
		case <-grace:
			break wait
		case <-deadline:
			break wait
		}
	}
	return bytes.Contains(got, []byte("i=32;OK")), bytes.Contains(got, []byte("i=31;OK")), answered
}

var cellSizeReply = regexp.MustCompile(`\x1b\[6;(\d+);(\d+)t`)

// queryCellSize asks the terminal how big one character cell is, in pixels
// (CSI 16 t), with the usual "\x1b[c" after it so we know when to stop
// waiting. The window's pixel size alone isn't enough: Ghostty's includes the
// padding around the text, so dividing it by the columns makes every cell a
// fraction too big, and images placed by cell drift off the map.
func queryCellSize(w *bufio.Writer, in <-chan []byte) (cw, ch int, ok bool) {
	w.WriteString("\x1b[16t\x1b[c")
	if w.Flush() != nil {
		return 0, 0, false
	}
	var got []byte
	deadline := time.After(500 * time.Millisecond)
	for {
		select {
		case b, open := <-in:
			if !open {
				return 0, 0, false
			}
			got = append(got, b...)
			if !da1Reply.Match(got) {
				continue
			}
			if m := cellSizeReply.FindSubmatch(got); m != nil {
				ch, _ = strconv.Atoi(string(m[1]))
				cw, _ = strconv.Atoi(string(m[2]))
				return cw, ch, cw > 0 && ch > 0
			}
			return 0, 0, false
		case <-deadline:
			return 0, 0, false
		}
	}
}

// cellSize is the size of a cell in pixels: what the terminal said, if that
// fits the window, else the window shared between the cells and rounded down
// (cells are whole pixels; padding is what's left over).
func cellSize(xp, yp float64, cols, rows, saidW, saidH int) (float64, float64) {
	if saidW > 0 && saidH > 0 && float64(saidW*cols) <= xp+0.5 && float64(saidH*rows) <= yp+0.5 {
		return float64(saidW), float64(saidH)
	}
	return math.Max(1, math.Floor(xp/float64(cols))), math.Max(1, math.Floor(yp/float64(rows)))
}

type tempFile struct {
	name string
	at   time.Time
}

type kitty struct {
	useFile bool // send big images through temp files
	inline  bool // the terminal takes images sent inline
	none    bool // the terminal can't show images: send it no image commands (some print them as text)
	pending []tempFile
	placed  map[int]int // slot -> image id currently shown there
	zb      bytes.Buffer
	zw      *zlib.Writer // reused: each new one costs about a megabyte
}

// upload sends image data under an id without showing it.
// format is 24 (RGB) or 32 (RGBA).
func (k *kitty) upload(w *bufio.Writer, id, format, iw, ih int, data []byte) error {
	if k.useFile {
		name, err := writeTemp(data)
		if err != nil {
			return err
		}
		k.pending = append(k.pending, tempFile{name, time.Now()})
		fmt.Fprintf(w, "\x1b_Ga=t,f=%d,s=%d,v=%d,t=t,i=%d,q=2;%s\x1b\\", format, iw, ih, id, b64(name))
		return nil
	}
	return k.uploadInline(w, id, format, iw, ih, data)
}

// uploadSmall sends a small image (a stripe tile, a label) inline when the
// terminal takes that: quicker than a temp file for each one.
func (k *kitty) uploadSmall(w *bufio.Writer, id, format, iw, ih int, data []byte) error {
	if k.inline {
		return k.uploadInline(w, id, format, iw, ih, data)
	}
	return k.upload(w, id, format, iw, ih, data)
}

func (k *kitty) uploadInline(w *bufio.Writer, id, format, iw, ih int, data []byte) error {
	k.zb.Reset()
	if k.zw == nil {
		k.zw, _ = zlib.NewWriterLevel(&k.zb, zlib.BestSpeed)
	} else {
		k.zw.Reset(&k.zb)
	}
	k.zw.Write(data)
	k.zw.Close()
	enc := base64.StdEncoding.EncodeToString(k.zb.Bytes())
	for i := 0; i < len(enc); i += 4096 {
		end := min(i+4096, len(enc))
		more := 1
		if end == len(enc) {
			more = 0
		}
		if i == 0 {
			fmt.Fprintf(w, "\x1b_Ga=t,f=%d,s=%d,v=%d,o=z,i=%d,q=2,m=%d;%s\x1b\\", format, iw, ih, id, more, enc[i:end])
		} else {
			fmt.Fprintf(w, "\x1b_Gm=%d;%s\x1b\\", more, enc[i:end])
		}
	}
	return nil
}

// place shows image id with its top-left corner at pixel (x, y). A slot is
// one thing on screen (a train's body, its ripple); showing a different image
// in a slot removes the old one. X and Y shift the image inside its first
// cell, which is what gives sub-cell, pixel-smooth movement.
func (k *kitty) place(w *bufio.Writer, slot, id int, x, y, cellW, cellH float64, z int) {
	x, y = math.Max(0, x), math.Max(0, y)
	col, row := int(x/cellW), int(y/cellH)
	ox := min(int(x-float64(col)*cellW), int(cellW)-1)
	oy := min(int(y-float64(row)*cellH), int(cellH)-1)
	fmt.Fprintf(w, "\x1b[%d;%dH\x1b_Ga=p,i=%d,p=1,X=%d,Y=%d,C=1,q=2,z=%d\x1b\\", row+1, col+1, id, ox, oy, z)
	// Take the old picture away only after the new one is up, so there's
	// never a moment with neither (a blink, if the terminal draws then).
	if prev, ok := k.placed[slot]; ok && prev != id {
		fmt.Fprintf(w, "\x1b_Ga=d,d=i,i=%d,q=2\x1b\\", prev)
	}
	k.placed[slot] = id
}

// hide takes whatever is shown in a slot off the screen.
func (k *kitty) hide(w *bufio.Writer, slot int) {
	if id, ok := k.placed[slot]; ok {
		fmt.Fprintf(w, "\x1b_Ga=d,d=i,i=%d,q=2\x1b\\", id)
		delete(k.placed, slot)
	}
}

func (k *kitty) deleteAll(w *bufio.Writer) {
	if !k.none {
		w.WriteString("\x1b_Ga=d,d=A,q=2\x1b\\")
	}
	k.placed = map[int]int{}
}

// reap removes uploaded temp files the terminal should have read by now
// (it normally deletes them itself; this is a safety net).
func (k *kitty) reap(all bool) {
	keep := k.pending[:0]
	for _, f := range k.pending {
		if all || time.Since(f.at) > 5*time.Second {
			os.Remove(f.name)
		} else {
			keep = append(keep, f)
		}
	}
	k.pending = keep
}
