// Trackside (still a spike): AI agents drawn as lines on a subway map in the
// terminal, rendered two ways from the same scene:
//
//	pixel   — real pixels through the Kitty graphics protocol (Ghostty, Kitty)
//	braille — 2x4 braille dots per cell plus truecolour, works almost anywhere
//
// It opens on a menu over a dimmed, running demo. The agents are still fake.
package main

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"image"
	"image/png"
	"math"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "hook": // run by an agent's hooks: silent, and always exits 0
			if len(os.Args) > 2 {
				switch os.Args[2] {
				case "claude":
					claudeHook(os.Stdin)
				case "codex":
					codexHook(os.Stdin)
				}
			}
			return
		case "setup":
			var ag hookAgent
			ok := len(os.Args) > 2
			if ok {
				ag, ok = hookAgentNamed(os.Args[2])
			}
			if !ok {
				fmt.Fprintln(os.Stderr, "usage: trackside setup claude|codex [-project DIR] [-remove] [-yes] [-print]")
				os.Exit(2)
			}
			if err := setupHooks(ag, os.Args[3:], os.Stdin, os.Stdout); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		case "mcp": // run by the Conductor's brain (see mcp.go)
			if err := serveMCP(os.Stdin, os.Stdout); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		case "emit":
			if err := emit(os.Args[2:]); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(2)
			}
			return
		}
	}
	mode := flag.String("mode", "auto", "auto, pixel or braille")
	theme := flag.String("theme", "cyber", "cyber (dark) or day (light)")
	fps := flag.Int("fps", 60, "frames per second")
	inline := flag.Bool("inline", false, "send images inline instead of through temp files")
	calm := flag.Bool("calm", false, "reduced motion: no pulse ripples")
	demo := flag.Bool("demo", false, "skip the menu and open the demo map")
	snap := flag.String("snapshot", "", "render one frame of the demo to a .png (pixel) or .txt (braille) file and exit")
	size := flag.String("size", "", "snapshot size: WxH pixels for .png, COLSxROWS for .txt")
	snapScreen := flag.String("screen", "map", "snapshot screen: menu, connect or map")
	snapAt := flag.Float64("at", 20, "snapshot this many seconds into the demo")
	snapCell := flag.String("cell", "14x30", "snapshot cell size in pixels, WxH (.png only)")
	flag.Parse()
	if _, ok := themes[*theme]; !ok {
		fmt.Fprintln(os.Stderr, "unknown -theme; use day or cyber")
		os.Exit(2)
	}

	var err error
	if *snap != "" {
		err = snapshot(*theme, *mode, *snap, *size, *snapCell, *snapScreen, *snapAt, *calm)
	} else {
		err = run(*demo, *calm, *mode, *theme, *fps, *inline)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

type label struct {
	row, col, width int
	text            string // may contain colour codes; width is what shows
	plain           string // the same text without colour codes
}

type App struct {
	sc           *Scene // the scene on screen: live or demo
	live, demo   *Scene
	script       *Demo
	tail         *Tail
	rebuilt      chan *Renderer // a map redrawn in the background (a line changed style)
	rebuilding   bool
	theme        string
	mode         string
	canPixel     bool
	cols, rows   int
	mapRows      int
	cellW, cellH float64
	r            *Renderer
	k            *kitty
	frameMS      float64
	paused       bool
	prevLabels   []label
	in           <-chan []byte // what the terminal sends: keys, and answers to questions
	keys         keyStream
	mapID        int          // the map's image id: 1 or 2, alternating so a new map never blinks
	textAlt      map[int]bool // per text slot: whether its picture is under its second id
	sent         map[int]bool // train, ripple and marker images the terminal has: each is made when first needed
	lastBraille  time.Time    // when braille was last drawn (it's drawn less often)
	text         textScreen   // braille: what the screen shows, so a frame sends only what changed
	frame        bytes.Buffer // braille: the frame being made, reused from frame to frame
	frameW       *bufio.Writer
	autoBraille  bool           // braille only because the pixel size couldn't be read: try pixels again
	retryPixels  time.Time      // ...at this time
	screen       string         // screenMenu, screenConnect or screenMap
	sel          int            // highlighted menu item
	conn         connectState   // the Connect screen
	chat         conductor      // the Conductor's chat drawer (c on the live map)
	published    []byte         // the live map as last written to live.json, for the Conductor's tools
	crew         []*crewMember  // the Conductor's crew (crew.go)
	crewEvents   chan crewEvent // what crew members say
	crewReqs     chan crewReq   // the brain's crew tool calls
	asks         []*ask         // questions waiting for your y or n, oldest first
	sock         string         // this window's socket for the brain's crew tools
	listener     net.Listener
	connectFirst bool // no agent was set up at launch: the menu offers to connect one first

	// Pixel mode only. Images are made when first needed and forgotten
	// whenever layout clears the screen.
	ty         *Type              // Menlo for the map's text; nil means terminal text
	textSig    map[int]string     // what each text image on screen shows, by slot
	stripeSets map[int]*stripeSet // candy-cane stripes, by line
	litSets    map[int]*litSet    // lit lines, by line
	litPending map[int]bool       // lit lines being drawn in the background
	litReady   chan litImages     // ...and here they come
	litGen     int                // bumped by layout, so stale ones are dropped
}

func run(demoFirst, calm bool, mode, theme string, fps int, forceInline bool) error {
	// The live map: catch up on recent events (agents may have been working
	// while Trackside was closed), then follow new ones.
	live := NewScene()
	live.ClearLabels()
	tail, recent := OpenTail(eventsPath(), 12*time.Hour)
	for _, e := range recent {
		live.Apply(e)
	}
	live.CheckAlive(time.Now(), alive)
	live.DropLost()           // sessions that ended while Trackside was closed aren't worth showing
	for i := 0; i < 40; i++ { // fast-forward so caught-up trains are already in place
		live.Update(0.5)
	}
	demo := NewScene()
	live.Calm, demo.Calm = calm, calm

	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return fmt.Errorf("run this in a terminal (or use -snapshot)")
	}
	if done, err := refreshHookCopy(); done || err != nil { // after a rebuild, the hooks run this build too
		debugf("refreshed the hooks' copy of Trackside: %v (error: %v)", done, err)
	}
	old, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	defer term.Restore(fd, old)

	w := bufio.NewWriterSize(os.Stdout, 1<<20)
	in := make(chan []byte, 64)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil {
				close(in)
				return
			}
			b := make([]byte, n)
			copy(b, buf[:n])
			in <- b
		}
	}()

	// Switch to Trackside's own screen first: a terminal that doesn't know
	// the image questions below may print them as text, and there they're
	// cleared with the first frame rather than left in your scrollback.
	w.WriteString("\x1b[?1049h\x1b[?25l")
	w.Flush()

	// Ask whether the terminal shows images. If it hasn't answered at all
	// (busy, or slow to start), ask once more rather than settle for braille.
	// macOS Terminal can't show images, so it isn't asked.
	var inlineOK, fileOK, answered bool
	if os.Getenv("TERM_PROGRAM") != "Apple_Terminal" {
		inlineOK, fileOK, answered = detectGraphics(w, in)
		if !answered {
			inlineOK, fileOK, answered = detectGraphics(w, in)
		}
	}
	debugf("graphics: TERM_PROGRAM %q, inline %v, temp files %v, terminal answered %v", os.Getenv("TERM_PROGRAM"), inlineOK, fileOK, answered)
	app := &App{live: live, demo: demo, script: NewDemo(), tail: tail, rebuilt: make(chan *Renderer, 1), litReady: make(chan litImages, 64),
		theme: theme, canPixel: inlineOK || fileOK, screen: screenMenu,
		crewEvents: make(chan crewEvent, 64), crewReqs: make(chan crewReq),
		k: &kitty{useFile: fileOK && !forceInline, inline: inlineOK, none: !inlineOK && !fileOK, placed: map[int]int{}}}
	app.in = in
	app.sc = app.backdrop()
	app.connectFirst = true
	for _, ag := range connectAgents {
		if ag.installed() {
			app.connectFirst = false
		}
	}
	// Always open on the menu (over the live map, dimmed, if agents are on
	// it). -demo goes straight to the demo.
	if demoFirst {
		app.screen, app.sc = screenMap, demo
	}
	switch {
	case mode == "braille":
		app.mode = "braille"
	case app.canPixel:
		app.mode = "pixel"
	default:
		app.mode = "braille" // the Display item on the menu says why
	}

	defer func() {
		app.stopCrew()
		app.closeCrew()
		app.chat.stop()
		app.k.deleteAll(w)
		w.WriteString("\x1b[0m\x1b[?25h\x1b[?1049l")
		w.Flush()
		app.k.reap(true)
	}()

	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	// Start the demo now, so its lines are in service from the first frame.
	for _, e := range app.script.Tick(0) {
		demo.Apply(e)
	}
	if err := app.layout(w); err != nil {
		return err
	}

	tick := time.NewTicker(time.Second / time.Duration(max(1, fps)))
	defer tick.Stop()
	last := time.Now()
	nextPoll, nextAlive := last, last
	for {
		relayout := false
		select {
		case ev := <-app.chat.events: // nil, and so never ready, until the Conductor is started
			app.chat.heard(ev)
		case ev := <-app.crewEvents:
			app.crewHeard(ev)
		case r := <-app.crewReqs:
			app.handleCrewReq(r)
		case b, ok := <-in:
			if !ok {
				return nil
			}
			for _, key := range app.keys.feed(b, time.Now()) {
				quit, again := app.handleKey(key)
				if quit {
					return nil
				}
				relayout = relayout || again
			}
		case <-winch:
			relayout = true
		case nr := <-app.rebuilt:
			app.rebuilding = false
			if err := app.swapMap(w, nr); err != nil {
				return err
			}
		case li := <-app.litReady:
			if err := app.gotLit(w, li); err != nil {
				return err
			}
		case now := <-tick.C:
			dt := math.Min(now.Sub(last).Seconds(), 0.1)
			last = now
			if app.autoBraille && now.After(app.retryPixels) { // pixels again, now the size may be known
				relayout = true
			}
			for _, key := range app.keys.flush(now) { // a lone Esc
				quit, again := app.handleKey(key)
				if quit {
					return nil
				}
				relayout = relayout || again
			}
			if !app.paused {
				for _, e := range app.script.Tick(dt) {
					app.demo.Apply(e)
				}
				app.live.Update(dt)
				app.demo.Update(dt)
			}
			if now.After(nextPoll) { // new events from the agents
				for _, e := range app.tail.Poll() {
					app.live.Apply(e)
					app.heard(e)
				}
				app.publishLive()
				nextPoll = now.Add(100 * time.Millisecond)
			}
			if now.After(nextAlive) { // agents that vanished without a goodbye
				app.live.CheckAlive(now, alive)
				nextAlive = now.Add(2 * time.Second)
			}
			app.restyle()
			if err := app.draw(w); err != nil {
				return err
			}
		}
		if relayout {
			if err := app.layout(w); err != nil {
				return err
			}
		}
	}
}

// Image ids: each train has 200 — its body at every angle and light level,
// then its ripple frames in its own colour and in the alarm colour.
func bodyID(train, step, level int) int { return 100 + train*200 + level*angleSteps + step }
func rippleID(train, f int, red bool) int {
	id := 100 + train*200 + fillLevels*angleSteps + f
	if red {
		id += rippleFrames
	}
	return id
}

// handleKey acts on one key press. It reports whether to quit and whether the
// screen needs laying out again.
func (a *App) handleKey(key string) (quit, relayout bool) {
	if len(a.asks) > 0 { // a question is waiting: y and n answer it, on any screen
		if key == "y" || key == "n" {
			if time.Since(a.asks[0].at) >= answerGrace { // a key already on its way doesn't count
				a.answer(key == "y")
			}
			return false, false
		}
		if key == "c" && !a.chat.open && a.chatFits() { // see the whole card, from any screen
			relayout := a.screen != screenMap || a.sc != a.live
			a.screen, a.sc, a.chat.open = screenMap, a.live, true
			return false, relayout
		}
		if a.chat.open && key != "esc" && key != "ctrl-c" {
			return false, false // typing waits until it's answered
		}
	}
	if a.chat.open { // typing goes into the message
		return a.chatKey(key), false
	}
	switch {
	case key == "q" || key == "ctrl-c":
		return true, false
	case key == "t":
		a.theme = nextTheme(a.theme)
		return false, true
	case key == "m":
		return false, a.switchDisplay()
	case a.screen != screenMap:
		return a.menuKey(key)
	case key == "esc":
		a.screen = screenMenu
		a.sc = a.backdrop()
		return false, true
	case key == "c" && a.sc == a.live && a.chatFits(): // the Conductor sees the live map, not the demo
		a.chat.open = true
	case key == "a" && a.sc == a.demo: // stands in for answering the demo's permission prompt
		for _, e := range a.script.Approve() {
			a.demo.Apply(e)
		}
	case key == " ":
		a.paused = !a.paused
	}
	return false, false
}

// backdrop is the scene behind the menu: the live map if any agent has
// been on it, else the demo.
func (a *App) backdrop() *Scene {
	if onMap, _ := a.live.Agents(); onMap > 0 {
		return a.live
	}
	return a.demo
}

// restyle redraws the map in the background when a line changes style (an
// agent connected or disconnected). It's the only part of the map that
// changes with agents, and it changes rarely, so the frame loop never waits
// on it; the new map is swapped in when it's ready.
func (a *App) restyle() {
	want := a.sc.LineStyles()
	if a.rebuilding || a.r == nil || slices.Equal(want, a.r.Styles) {
		return
	}
	a.rebuilding = true
	sc, w, h, st, th, dim := a.sc, a.r.W, a.r.H, a.r.St, a.r.Th, a.r.Dim
	go func() {
		nr := NewRenderer(sc, w, h, st, th, want)
		nr.Dim = dim
		a.rebuilt <- nr
	}()
}

// swapMap shows a map redrawn by restyle, if it still fits what's on
// screen (the window, theme or scene may have changed meanwhile).
func (a *App) swapMap(w *bufio.Writer, nr *Renderer) error {
	if a.r == nil || nr.W != a.r.W || nr.H != a.r.H || nr.Th != a.r.Th || nr.St != a.r.St {
		return nil
	}
	nr.frame = a.r.frame
	nr.stripeCache = a.r.stripeCache // same size, same lines: same stripes
	nr.litCache = a.r.litCache
	a.r = nr
	if a.mode != "pixel" {
		return nil
	}
	// Send the new map under the other of two ids, show it, and only then
	// take the old one away: replacing an image in place blanks it first.
	a.mapID = 3 - a.mapID
	if err := a.uploadMap(w, nr, a.mapID); err != nil {
		return err
	}
	a.k.place(w, 0, a.mapID, 0, 0, a.cellW, a.cellH, zMap)
	return w.Flush()
}

// uploadMap sends the map as one image as tall as the window: the map, then
// plain land below it for the status box to sit on.
func (a *App) uploadMap(w *bufio.Writer, r *Renderer, id int) error {
	full := max(r.H, int(a.cellH*float64(a.rows)))
	rgb := make([]byte, r.W*full*3)
	r.FlatRGB8(rgb[:r.W*r.H*3])
	p := r.Th.Paper
	pr, pg, pb := to8(p.R), to8(p.G), to8(p.B)
	for i := r.W * r.H * 3; i < len(rgb); i += 3 {
		rgb[i], rgb[i+1], rgb[i+2] = pr, pg, pb
	}
	return a.k.upload(w, id, 24, r.W, full, rgb)
}

// Image layers, bottom to top. Below -1073741824 the terminal draws images
// under cell background colours too, so coloured text shows on top.
const (
	zMap    = -1073741833
	zLit    = -1073741832 // working agents' lines, in full colour over their pale ones
	zStripe = -1073741831 // candy-cane stripes on a line waiting for approval
	zRipple = -1073741830
	zTrain  = -1073741829
	zMarker = -1073741828
	zText   = -1073741827
)

// Line markers: one image per line, shown in slot markerSlot+line. The status
// box, when it's drawn as an image, is one more.
const (
	markerID   = 50
	markerSlot = 100
	boxID      = 60
	boxSlot    = 110
)

// markerSize is the ring's diameter in pixels: a little taller than a line
// of text, so the letter sits inside it.
func (a *App) markerSize() int { return int(math.Round(a.cellH * 1.2)) }

func bgSeq(c RGB) string { return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", to8(c.R), to8(c.G), to8(c.B)) }
func fgSeq(c RGB) string { return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", to8(c.R), to8(c.G), to8(c.B)) }

// layout (re)builds everything that depends on the window size, view or theme.
func (a *App) layout(w *bufio.Writer) error {
	if a.rebuilding { // let a background redraw finish before touching the scene's colours
		<-a.rebuilt
		a.rebuilding = false
	}
	th := themes[a.theme]
	a.live.ApplyTheme(th)
	a.demo.ApplyTheme(th)
	a.cols, a.rows = 100, 30
	var xp, yp float64
	if ws, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ); err == nil {
		a.cols, a.rows = int(ws.Col), int(ws.Row)
		xp, yp = float64(ws.Xpixel), float64(ws.Ypixel)
	}
	a.mapRows = max(a.rows-4, 4) // a blank row, two rows of agents, a help row

	// Pixel mode needs the size of a cell in pixels. Ask the terminal (the
	// window's own size can include padding); failing that, share the
	// window's pixels out; failing that (Ghostty can briefly report no pixel
	// size while a window is resized), keep the last size we had. Only when
	// there's none at all does this frame fall back to braille, and pixels
	// are tried again shortly.
	if a.autoBraille && a.canPixel {
		a.mode, a.autoBraille = "pixel", false
	}
	if a.mode == "pixel" {
		saidW, saidH := 0, 0
		if a.in != nil {
			saidW, saidH, _ = queryCellSize(w, a.in)
		}
		switch {
		case xp > 0 && yp > 0:
			a.cellW, a.cellH = cellSize(xp, yp, a.cols, a.rows, saidW, saidH)
		case saidW > 0 && saidH > 0:
			a.cellW, a.cellH = float64(saidW), float64(saidH)
		case a.cellW > 0 && a.cellH > 0: // keep the last known size
		default:
			a.mode, a.autoBraille, a.retryPixels = "braille", true, time.Now().Add(time.Second)
		}
		debugf("layout %dx%d cells, window %.0fx%.0f px, terminal says cell %dx%d, using %.0fx%.0f, mode %s",
			a.cols, a.rows, xp, yp, saidW, saidH, a.cellW, a.cellH, a.mode)
	}
	debugf("layout: screen %s, theme %s, mode %s (pixels possible: %v)", a.screen, a.theme, a.mode, a.canPixel)
	a.k.deleteAll(w)
	a.textSig, a.stripeSets, a.litSets, a.litPending = map[int]string{}, nil, nil, nil // their images are gone
	a.sent = map[int]bool{}
	a.litGen++
	// Clear with the default background: a cell with its own background
	// colour would cover the map image.
	w.WriteString("\x1b[0m\x1b[2J")
	a.text.reset()
	a.prevLabels = nil

	a.ty = nil
	if a.mode != "pixel" {
		a.r = NewRenderer(a.sc, a.cols*2, a.mapRows*4, brailleStyle, th, a.sc.LineStyles())
		a.r.Dim = dimFor(a.screen)
		return nil
	}
	if f := loadFont(); f != nil {
		a.ty = NewType(f)
	}

	// Pixel mode: draw the map once at the screen's own resolution, so
	// nothing gets stretched. When only the dimming changed (menu to map and
	// back), the map drawn last time is sent again instead.
	W, H := int(a.cellW*float64(a.cols)), int(a.cellH*float64(a.mapRows))
	if r := a.r; r == nil || r.flat == nil || r.sc != a.sc || r.W != W || r.H != H || r.Th != th || r.St != pixelStyle || !slices.Equal(r.Styles, a.sc.LineStyles()) {
		a.r = NewRenderer(a.sc, W, H, pixelStyle, th, a.sc.LineStyles())
	}
	a.r.Dim = dimFor(a.screen) // set before the map and train images are made
	a.mapID = 1
	if err := a.uploadMap(w, a.r, a.mapID); err != nil {
		return err
	}
	a.k.place(w, 0, a.mapID, 0, 0, a.cellW, a.cellH, zMap)
	for i, ln := range a.sc.Lines {
		if a.ty != nil {
			break // markers are drawn with their text, when they're needed
		}
		if err := a.send(w, markerID+i, func() *Canvas { return a.r.MarkerSprite(ln.Color, a.markerSize()) }); err != nil {
			return err
		}
	}
	return w.Flush()
}

// send gives the terminal image id the first time it's needed. Only the
// pictures trains actually show get made: a train has 64 (16 angles, 4
// light levels) and 24 ripple frames, but shows one or two at a time.
func (a *App) send(w *bufio.Writer, id int, draw func() *Canvas) error {
	if a.sent[id] {
		return nil
	}
	c := draw()
	buf := make([]byte, c.W*c.H*4)
	c.RGBA8(buf)
	a.sent[id] = true
	return a.k.upload(w, id, 32, c.W, c.H, buf)
}

func (a *App) draw(w *bufio.Writer) error {
	start := time.Now()
	th := themes[a.theme]
	w.WriteString("\x1b[?2026h") // synchronized update: show the frame all at once
	textBG := "\x1b[49m"         // default background, so the map image shows through
	out := w                     // where the text goes: to the terminal, or (braille) into a frame first
	if a.mode == "pixel" {
		if err := a.drawLitLines(w); err != nil {
			return err
		}
		if err := a.drawStripes(w); err != nil {
			return err
		}
		bs, rs := float64(a.r.BodySize()), float64(a.r.RippleSize())
		for ti, t := range a.sc.Trains {
			if !t.Shown() { // no agent, or its agent disconnected: no train
				a.k.hide(w, 1+ti*2)
				a.k.hide(w, 2+ti*2)
				continue
			}
			pos, ang := t.Line.Path.At(t.S)
			p := a.r.V.P(pos)
			if rp, ok := rippleFor(a.sc, t); ok {
				f, held := int(rp*rippleFrames)%rippleFrames, t.Held()
				col := t.Line.Color
				if held {
					col = alarm
				}
				if err := a.send(w, rippleID(ti, f, held), func() *Canvas { return a.r.RippleSprite(col, f) }); err != nil {
					return err
				}
				a.k.place(w, 2+ti*2, rippleID(ti, f, held), p.X-rs/2, p.Y-rs/2, a.cellW, a.cellH, zRipple)
			} else {
				a.k.hide(w, 2+ti*2)
			}
			step, lv := angleStep(ang), fillLevel(t.Fill)
			if err := a.send(w, bodyID(ti, step, lv), func() *Canvas { return a.r.BodySprite(t.Line.Color, step, lv) }); err != nil {
				return err
			}
			a.k.place(w, 1+ti*2, bodyID(ti, step, lv), p.X-bs/2, p.Y-bs/2, a.cellW, a.cellH, zTrain)
		}
		if a.ty != nil { // markers and the status box, as images
			if err := a.drawText(w, th); err != nil {
				return err
			}
		} else { // each line's marker ring, centred on the cell where its letter goes
			ms := float64(a.markerSize())
			placed := map[int]bool{}
			for _, m := range a.markers() {
				cx, cy := (float64(m.col)-0.5)*a.cellW, (float64(m.row)-0.5)*a.cellH
				a.k.place(w, markerSlot+m.line, markerID+m.line, cx-ms/2, cy-ms/2, a.cellW, a.cellH, zMarker)
				placed[m.line] = true
			}
			for i := range a.sc.Lines {
				if !placed[i] {
					a.k.hide(w, markerSlot+i)
				}
			}
		}
		// Text over an image stays until overwritten, so blank old labels.
		for _, l := range a.prevLabels {
			fmt.Fprintf(w, "\x1b[%d;%dH\x1b[0m%s", l.row, l.col, strings.Repeat(" ", l.width))
		}
	} else {
		// Braille rewrites every cell as text, which is a lot for a terminal
		// to take 60 times a second; 20 is plenty for dots.
		if time.Since(a.lastBraille) < 50*time.Millisecond {
			w.WriteString("\x1b[?2026l")
			return w.Flush()
		}
		a.lastBraille = time.Now()
		// The whole frame goes into a buffer first, and only the cells
		// that changed are sent (see textscreen.go): no flicker in a
		// terminal without synchronized updates, like macOS Terminal.
		a.frame.Reset()
		if a.frameW == nil {
			a.frameW = bufio.NewWriterSize(&a.frame, 64<<10)
		}
		out = a.frameW
		a.r.Braille(out, a.sc, a.cols, a.mapRows, false)
		textBG = bgSeq(th.Paper)
	}
	a.prevLabels = a.overlay(th)
	for _, l := range a.prevLabels {
		fmt.Fprintf(out, "\x1b[%d;%dH\x1b[0m%s%s\x1b[0m", l.row, l.col, textBG, strings.ReplaceAll(l.text, "\x1b[0m", "\x1b[0m"+textBG))
	}
	if a.screen == screenMap {
		if a.ty == nil { // otherwise it's an image, drawn with the markers
			a.statusBox(out, th)
		}
	} else { // no legend behind the menu: just the background colour
		for r := a.mapRows + 1; r <= a.rows; r++ {
			fmt.Fprintf(out, "\x1b[%d;1H\x1b[0m%s\x1b[2K", r, bgSeq(th.Paper))
		}
	}
	if out != w {
		out.Flush()
		a.text.send(w, a.frame.Bytes(), a.cols, a.rows)
	}
	w.WriteString("\x1b[?2026l")
	err := w.Flush()
	a.k.reap(false)
	a.frameMS = a.frameMS*0.9 + float64(time.Since(start).Microseconds())/1000*0.1
	return err
}

// anchor finds the cell where text of the given width should start so it
// sits on one side of point p, as close as it can without touching the
// circle of radius rad (world units) drawn around p. onLine says a line runs
// through p, so text beside it must also clear a diagonal; a tick's tip has
// no line through it, so its label can sit right against it.
func (a *App) anchor(p Pt, side string, width int, rad float64, onLine bool) (row, col int) {
	cw := float64(a.r.W) / float64(a.cols)
	ch := float64(a.r.H) / float64(a.mapRows)
	q := a.r.V.P(p)
	rp := rad * a.r.V.K
	// Letters don't fill the whole cell height, so a circle on a line may dip
	// a little into the label's row without touching the text. A tick's tip
	// is different: it points straight at the letters, so keep a clear gap.
	slack := 0.3 * ch
	if !onLine {
		slack = -0.08 * ch
	}
	top, bottom := q.Y-rp+slack, q.Y+rp-slack
	up := int(math.Floor(top/ch)) - 1   // last row that ends above the circle
	down := int(math.Ceil(bottom / ch)) // first row that starts below it
	mid, c := int(q.Y/ch), int(q.X/cw)
	// Beside a point on a line, also clear a diagonal through it: within the
	// point's own row a 45° line reaches half a row sideways.
	side2 := rp + 0.6*cw
	if onLine {
		side2 = math.Max(rp, ch/2) + 0.4*cw
	}
	switch side {
	case "t":
		row, col = up, c-width/2
	case "b":
		row, col = down, c-width/2
	case "tl":
		row, col = up, int(math.Floor((q.X-rp)/cw))-width
	case "tr":
		row, col = up, int(math.Ceil((q.X+rp)/cw))
	case "bl":
		row, col = down, int(math.Floor((q.X-rp)/cw))-width
	case "br":
		row, col = down, int(math.Ceil((q.X+rp)/cw))
	case "t0":
		row, col = up, c
	case "b0":
		row, col = down, c
	case "l":
		row, col = mid, int(math.Floor((q.X-side2)/cw))-width
	default: // "r"
		row, col = mid, int(math.Ceil((q.X+side2)/cw))
	}
	return row + 1, col + 1 // terminals count from 1
}

// entry is where a line's drawn stretch begins (its first terminus) —
// that's where its name goes.
func (a *App) entry(ln *Line) Pt {
	p, _ := ln.Path.At(a.r.Span[ln][0])
	return p
}

// marker is where a line's marker sits: the cell of its letter, at the
// start of the line, with the line's italic tag beside it.
type marker struct {
	line     int // index into the scene's lines
	row, col int // the letter's cell
	tag      string
}

// markers places a marker for every line with an agent. Nothing else on
// the map is written in words: stations, states and approvals show as
// shapes, and the status box at the bottom says the rest.
var oppositeSide = map[string]string{"r": "l", "l": "r", "tr": "tl", "tl": "tr", "br": "bl", "bl": "br"}

func (a *App) markers() []marker {
	var out []marker
	for i, t := range a.sc.Trains {
		if t.Agent == nil {
			continue
		}
		ln, tag := t.Line, clip(t.Agent.Name, 16)
		width := a.markerCells(tag)
		// Put the marker on its usual side of the line. If it doesn't fit there
		// (a narrow window), use the opposite side rather than squeezing it
		// back over the line.
		fits := func(col int) bool { return col >= 2 && col+width-1 <= a.cols }
		side := ln.BadgeSide
		row, col := a.anchor(a.entry(ln), side, width, a.r.St.Line/2+1.5, true)
		if !fits(col) {
			if other, ok := oppositeSide[side]; ok {
				if r2, c2 := a.anchor(a.entry(ln), other, width, a.r.St.Line/2+1.5, true); fits(c2) {
					row, col = r2, c2
				}
			}
		}
		col = max(2, min(col, a.cols-width+1)) // leave room for the ring around the letter
		if row >= 1 && row <= a.mapRows {
			out = append(out, marker{i, row, col, tag})
		}
	}
	return out
}

// labels is the only text on the map: each line's letter (sitting in its
// ring) and a light italic tag saying what the line is.
func (a *App) labels(th Theme) []label {
	var out []label
	for _, m := range a.markers() {
		ln := a.sc.Lines[m.line]
		letter := fgSeq(ln.Color) + "\x1b[1m" + ln.Code + "\x1b[22m"
		if a.mode != "pixel" { // no ring images in braille: a coloured block instead
			letter = bgSeq(ln.Color) + fgSeq(th.Paper) + "\x1b[1m" + ln.Code + "\x1b[0m"
		}
		plain := ln.Code + "  " + m.tag
		out = append(out, label{m.row, m.col, len([]rune(plain)),
			letter + "  " + fgSeq(th.Faint) + "\x1b[3m" + m.tag + "\x1b[23m", plain})
	}
	return out
}

// boxEntry is one line's entry in the status box: its letter and tag, plus a
// word only when something needs saying — an agent was just given work,
// needs approval, disconnected, or came back. An entry with no code is a
// message instead.
type boxEntry struct {
	code, tag, note string
	col, noteCol    RGB
	alert           bool // the note is the alarm: bold
}

func (a *App) boxEntries(th Theme) []boxEntry {
	var out []boxEntry
	for _, t := range a.sc.Trains {
		ag := t.Agent
		if ag == nil {
			continue
		}
		ln := t.Line
		e := boxEntry{code: ln.Code, tag: clip(ag.Name, 16), col: ln.Color, noteCol: th.Faint}
		switch {
		case ag.State == stateHeld:
			e.note, e.noteCol, e.alert = "needs approval", alarm, true
		case ag.State == stateLost:
			e.note = "disconnected"
		case time.Since(ag.Back) < 5*time.Second:
			e.note, e.noteCol = "reconnected", ln.Color
		case time.Since(ag.Greeted) < 5*time.Second && ag.Source != "demo": // new on the map: say so, so it's easy to spot
			e.note, e.noteCol = "connected", ln.Color
		case ag.State == stateWorking && time.Since(ag.Prompted) < 5*time.Second:
			e.note, e.noteCol = "prompted", ln.Color
		}
		out = append(out, e)
	}
	if len(out) == 0 {
		out = append(out, boxEntry{tag: "No agents connected yet · esc, then Connect an agent"})
	}
	return out
}

// boxKeys is the key help in the box's bottom border.
func (a *App) boxKeys() string {
	keys := "esc menu · c conductor · t theme · q quit"
	if a.sc == a.demo {
		keys = "esc menu · a approve · t theme · q quit"
	}
	if a.mode == "braille" && a.canPixel { // say how to get the pixel map back
		keys = "m pixels · " + keys
	}
	if a.paused {
		keys = "paused · " + keys
	}
	return keys
}

// statusBox is the light box under the map, in terminal text.
func (a *App) statusBox(w *bufio.Writer, th Theme) {
	paper := bgSeq(th.Paper)
	for r := a.mapRows + 1; r <= a.rows; r++ {
		fmt.Fprintf(w, "\x1b[%d;1H\x1b[0m%s\x1b[2K", r, paper)
	}
	faint := fgSeq(th.Faint)
	type entry struct{ plain, styled string }
	var entries []entry
	for _, b := range a.boxEntries(th) {
		if b.code == "" {
			entries = append(entries, entry{b.tag, faint + "\x1b[3m" + b.tag + "\x1b[23m"})
			continue
		}
		e := entry{b.code + " " + b.tag,
			fgSeq(b.col) + "\x1b[1m" + b.code + "\x1b[22m " + faint + "\x1b[3m" + b.tag + "\x1b[23m"}
		if b.note != "" {
			bold := ""
			if b.alert {
				bold = "\x1b[1m"
			}
			e.plain += " · " + b.note
			e.styled += faint + " · " + fgSeq(b.noteCol) + bold + b.note + "\x1b[22m"
		}
		entries = append(entries, e)
	}

	// Fill two rows, left to right.
	inner := max(20, a.cols-6)
	var rows [2][]entry
	var widths [2]int
	r := 0
	for _, e := range entries {
		n := len([]rune(e.plain))
		if widths[r] > 0 && widths[r]+3+n > inner {
			if r == 1 {
				break
			}
			r++
		}
		if widths[r] > 0 {
			widths[r] += 3
		}
		widths[r] += n
		rows[r] = append(rows[r], e)
	}
	keys := a.boxKeys()
	bw := max(widths[0], widths[1], len([]rune(keys))+2) + 4 // box width, borders included
	edge := fgSeq(th.Faint.Mix(th.Paper, 0.55))
	fmt.Fprintf(w, "\x1b[%d;2H%s%s╭%s╮", a.mapRows+1, paper, edge, strings.Repeat("─", bw-2))
	for i, row := range rows {
		fmt.Fprintf(w, "\x1b[%d;2H%s│ ", a.mapRows+2+i, edge)
		for j, e := range row {
			if j > 0 {
				w.WriteString("   ")
			}
			w.WriteString(e.styled + paper)
		}
		fmt.Fprintf(w, "%s%s │", strings.Repeat(" ", bw-4-widths[i]), edge)
	}
	fmt.Fprintf(w, "\x1b[%d;2H%s╰─ %s%s %s╯\x1b[0m", a.mapRows+4, edge, faint+keys+edge, "",
		strings.Repeat("─", max(0, bw-5-len([]rune(keys)))))
}

var ansi = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// snapshot renders the demo `at` seconds in (or, with TRACKSIDE_SNAPSHOT=live,
// the live map from the events file) to a file, for checking the look
// without a terminal.
func snapshot(theme, mode, path, size, cell, screen string, at float64, calm bool) error {
	th := themes[theme]
	sc, live := NewScene(), NewScene()
	app := &App{sc: sc, demo: sc, live: live, screen: screen, theme: theme}
	if os.Getenv("TRACKSIDE_SNAPSHOT") == "live" {
		live.ClearLabels()
		_, recent := OpenTail(eventsPath(), 12*time.Hour)
		for _, e := range recent {
			live.Apply(e)
		}
		live.CheckAlive(time.Now(), alive)
		live.DropLost()           // sessions that ended while Trackside was closed aren't worth showing
		for i := 0; i < 40; i++ { // as on launch: caught-up trains travel to where they are
			live.Update(0.5)
		}
		app.sc, sc = live, live
	} else {
		d := NewDemo()
		d.Start = time.Now().Add(-time.Duration(at * float64(time.Second)))
		for t := 0.0; t < at; t += 1.0 / 30 {
			for _, e := range d.Tick(1.0 / 30) {
				sc.Apply(e)
			}
			sc.Update(1.0 / 30)
		}
	}
	sc.Calm = calm
	sc.ApplyTheme(th)
	var x, y int
	if size != "" {
		if _, err := fmt.Sscanf(size, "%dx%d", &x, &y); err != nil {
			return fmt.Errorf("bad -size %q", size)
		}
	}
	if strings.HasSuffix(path, ".png") {
		if x == 0 {
			x, y = 1400, 840
		}
		// Lay the window out in cells as a terminal would.
		var cw, ch int
		if _, err := fmt.Sscanf(cell, "%dx%d", &cw, &ch); err != nil || cw < 1 || ch < 1 {
			return fmt.Errorf("bad -cell %q", cell)
		}
		app.cols, app.rows = x/cw, y/ch
		app.mapRows = max(app.rows-4, 4)
		var ty *Type
		if f := loadFont(); f != nil {
			ty = NewType(f)
		}
		if mode == "braille" {
			// Braille is text: draw a frame exactly as Trackside would to a
			// terminal (one that can't show images), and replay it on a
			// pretend one.
			app.mode, app.k = "braille", &kitty{none: true, placed: map[int]int{}}
			app.r = NewRenderer(sc, app.cols*2, app.mapRows*4, brailleStyle, th, sc.LineStyles())
			app.r.Dim = dimFor(screen)
			var out bytes.Buffer
			bw := bufio.NewWriter(&out)
			if err := app.draw(bw); err != nil {
				return err
			}
			grid := newTermGrid(app.cols, app.rows, th.Label, th.Paper)
			grid.Write(out.Bytes())
			return writePNG(path, grid.Render(ty, cw, ch))
		}
		// Pixel mode: the map, stripes and trains, then the text images.
		// (The menu card is terminal text, so it isn't in the picture.)
		app.mode, app.cellW, app.cellH, app.ty = "pixel", float64(cw), float64(ch), ty
		r := NewRenderer(sc, app.cols*cw, app.mapRows*ch, pixelStyle, th, sc.LineStyles())
		r.Dim = dimFor(screen)
		app.r = r
		comp := r.Composite(sc, true)
		comp.Tint(th.Paper, r.Dim)
		frame := NewCanvas(r.W, app.rows*ch)
		frame.Fill(th.Paper)
		copy(frame.Pix, comp.Pix)
		if app.ty != nil {
			for _, s := range app.textSprites(th) {
				frame.Blit(s.draw(), int(s.x), int(s.y))
			}
		}
		return writePNG(path, frame)
	}
	if x == 0 {
		x, y = 160, 45
	}
	r := NewRenderer(sc, x*2, y*4, brailleStyle, th, sc.LineStyles())
	r.Dim = dimFor(screen)
	var b bytes.Buffer
	bw := bufio.NewWriter(&b)
	r.Braille(bw, sc, x, y, true)
	bw.WriteString("\n")
	bw.Flush()
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		return err
	}
	// Also write a plain-text copy with the labels laid over the dots, to
	// check where labels land without a terminal.
	grid := strings.Split(ansi.ReplaceAllString(b.String(), ""), "\n")
	rows := make([][]rune, len(grid))
	for i, g := range grid {
		rows[i] = []rune(g)
	}
	app.r, app.cols, app.mapRows, app.rows = r, x, y, y
	for _, l := range app.overlay(th) {
		for i, ch := range []rune(l.plain) {
			if row, col := l.row-1, l.col-1+i; row < len(rows) && col < len(rows[row]) {
				rows[row][col] = ch
			}
		}
	}
	var out strings.Builder
	for _, rr := range rows {
		out.WriteString(string(rr) + "\n")
	}
	return os.WriteFile(strings.TrimSuffix(path, ".txt")+".labels.txt", []byte(out.String()), 0o644)
}

// debugf notes what Trackside decided, and why, in ~/.trackside/trackside.log
// when TRACKSIDE_DEBUG=1. Never anything an agent said or did.
func debugf(format string, args ...any) {
	if os.Getenv("TRACKSIDE_DEBUG") != "1" {
		return
	}
	os.MkdirAll(dataDir(), 0o700)
	f, err := os.OpenFile(filepath.Join(dataDir(), "trackside.log"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s "+format+"\n", append([]any{time.Now().Format("15:04:05.000")}, args...)...)
}

// writePNG saves an opaque canvas as a PNG file.
func writePNG(path string, c *Canvas) error {
	rgb := make([]byte, c.W*c.H*3)
	c.RGB8(rgb)
	img := image.NewRGBA(image.Rect(0, 0, c.W, c.H))
	for i, j := 0, 0; i < len(rgb); i, j = i+3, j+4 {
		img.Pix[j], img.Pix[j+1], img.Pix[j+2], img.Pix[j+3] = rgb[i], rgb[i+1], rgb[i+2], 255
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}
