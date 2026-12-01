package main

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Screens. Trackside always opens on the menu. Behind it, dimmed, is the live
// map when agents are on it, or else the running demo. The first item opens
// the live map and says how many agents are connected, so it's one keypress
// away.
const (
	screenMenu    = "menu"
	screenConnect = "connect"
	screenClear   = "clear" // asks before clearing the live map
	screenMap     = "map"
)

// The menu's items.
const (
	itemLive    = "live"
	itemConnect = "connect"
	itemDemo    = "demo"
	itemClear   = "clear"
	itemDisplay = "display"
	itemQuit    = "quit"
)

// menuOrder is the menu's items in order. When no agent was set up as
// Trackside started, connecting one comes first.
func (a *App) menuOrder() []string {
	if a.connectFirst {
		return []string{itemConnect, itemLive, itemDemo, itemClear, itemDisplay, itemQuit}
	}
	return []string{itemLive, itemConnect, itemDemo, itemClear, itemDisplay, itemQuit}
}

// menuItems are the choices on the menu, as shown; the live map's says how
// many agents are connected.
func (a *App) menuItems() []string {
	var out []string
	for _, item := range a.menuOrder() {
		switch item {
		case itemLive:
			live := "Live map"
			if a.live != nil {
				if _, n := a.live.Agents(); n == 1 {
					live = "Live map · 1 agent connected"
				} else if n > 1 {
					live = fmt.Sprintf("Live map · %d agents connected", n)
				}
			}
			out = append(out, live)
		case itemConnect:
			out = append(out, "Connect an agent")
		case itemDemo:
			out = append(out, "Watch the demo")
		case itemClear:
			out = append(out, "Clear the live map")
		case itemDisplay:
			out = append(out, a.displayItem())
		case itemQuit:
			out = append(out, "Quit")
		}
	}
	return out
}

// displayItem says how the map is drawn, and switches it when chosen:
// pixels (images, in terminals with the Kitty graphics protocol, such as
// Ghostty and Kitty) or braille (text, which works anywhere).
func (a *App) displayItem() string {
	switch {
	case !a.canPixel:
		return "Display: braille (no image support here)"
	case a.mode == "pixel":
		return "Display: pixels · enter for braille"
	}
	return "Display: braille · enter for pixels"
}

// switchDisplay flips between pixels and braille, when pixels are possible.
func (a *App) switchDisplay() bool {
	switch {
	case a.mode == "pixel":
		a.mode = "braille"
	case a.canPixel:
		a.mode = "pixel"
	default:
		return false
	}
	a.autoBraille = false // a choice, not a fallback
	return true
}

// dimFor is how far the map fades toward the background on each screen.
func dimFor(screen string) float32 {
	if screen == screenMap {
		return 0
	}
	return 0.6
}

// parseKeys turns raw terminal input into key names: "up", "down", "esc",
// "enter", "ctrl-c", or the character typed. Replies the terminal sends on
// its own (escape sequences, graphics acknowledgements) are skipped.
func parseKeys(b []byte) []string {
	keys, rest := splitKeys(b)
	if len(rest) == 1 { // a lone ESC on its own is the Esc key
		keys = append(keys, "esc")
	}
	return keys
}

// splitKeys is parseKeys for a stream of reads. An escape sequence cut off
// at the end of b (a terminal reply split across two reads, say) comes back
// as rest, to go in front of the next read: read on its own, its tail would
// look like keys — a stray "t" switching the theme, an ESC opening the menu.
func splitKeys(b []byte) (keys []string, rest []byte) {
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch {
		case c == 0x1b && i+1 == len(b): // ESC at the very end: the Esc key, or the start of a sequence
			return keys, b[i:]
		case c == 0x1b && (b[i+1] == '[' || b[i+1] == 'O'):
			j := i + 2
			for j < len(b) && (b[j] < 0x40 || b[j] > 0x7e) {
				j++
			}
			if j == len(b) { // no final byte yet
				return keys, b[i:]
			}
			switch b[j] {
			case 'A':
				keys = append(keys, "up")
			case 'B':
				keys = append(keys, "down")
			}
			i = j
		case c == 0x1b && b[i+1] == '_': // a graphics reply: skip to its end
			j := i + 2
			for j+1 < len(b) && !(b[j] == 0x1b && b[j+1] == '\\') {
				j++
			}
			if j+1 >= len(b) { // not finished yet
				return keys, b[i:]
			}
			i = j + 1
		case c == 0x1b:
			keys = append(keys, "esc")
		case c == '\r' || c == '\n':
			keys = append(keys, "enter")
		case c == 3:
			keys = append(keys, "ctrl-c")
		case c == 0x7f || c == 8:
			keys = append(keys, "backspace")
		case !utf8.FullRune(b[i:]): // a character cut off at the end of the read: wait for the rest
			return keys, b[i:]
		default: // a character, which may take several bytes (é, ’, emoji)
			r, n := utf8.DecodeRune(b[i:])
			keys = append(keys, string(r))
			i += n - 1
		}
	}
	return keys, nil
}

// keyStream reads keys from successive reads, holding back a cut-off escape
// sequence until the rest of it arrives.
type keyStream struct {
	carry []byte
	at    time.Time
}

func (ks *keyStream) feed(b []byte, now time.Time) []string {
	keys, rest := splitKeys(append(append([]byte{}, ks.carry...), b...))
	if len(rest) > 4096 { // not a reply we're waiting for: let it go
		rest = nil
	}
	ks.carry, ks.at = rest, now
	return keys
}

// flush stops waiting for the rest of a sequence after a moment: a lone ESC
// was the Esc key, and anything longer is dropped.
func (ks *keyStream) flush(now time.Time) []string {
	if len(ks.carry) == 0 || now.Sub(ks.at) < 60*time.Millisecond {
		return nil
	}
	lone := len(ks.carry) == 1
	ks.carry = nil
	if lone {
		return []string{"esc"}
	}
	return nil
}

// menuKey handles a key on the menu or connect screen. It reports whether to
// quit and whether the screen needs rebuilding (the map's dimming changes).
func (a *App) menuKey(key string) (quit, relayout bool) {
	switch a.screen {
	case screenConnect:
		return a.connectKey(key)
	case screenClear:
		return a.clearKey(key)
	}
	n := len(a.menuItems())
	switch key {
	case "up", "k":
		a.sel = (a.sel + n - 1) % n
	case "down", "j":
		a.sel = (a.sel + 1) % n
	case "1", "2", "3", "4", "5", "6":
		if i := int(key[0] - '1'); i < n {
			a.sel = i
			return a.open()
		}
	case "enter":
		return a.open()
	}
	return false, false
}

func (a *App) open() (quit, relayout bool) {
	switch a.menuOrder()[a.sel] {
	case itemLive:
		a.screen, a.sc = screenMap, a.live
		return false, true
	case itemConnect:
		a.openConnect()
	case itemDemo:
		a.screen, a.sc = screenMap, a.demo
		return false, true
	case itemClear:
		a.screen = screenClear
	case itemDisplay:
		return false, a.switchDisplay()
	case itemQuit:
		return true, false
	}
	return false, false
}

// panel is the small card in the middle of the menu screens: flat, a thin
// border, no shadow, with the demo still running around it. It's returned as
// labels (one per row) so it draws like any other text over the map.
func (a *App) panel(th Theme) []label {
	const inner = 46 // text width inside the card
	bold, faint, text := "\x1b[1m", fgSeq(th.Faint), fgSeq(th.Label)
	var rows [][2]string // plain, styled
	add := func(plain, styled string) { rows = append(rows, [2]string{plain, styled}) }

	switch a.screen {
	case screenConnect:
		rows = append(rows, a.connectRows(th, inner)...)
	case screenClear:
		rows = append(rows, a.clearRows(th, inner)...)
	default:
		// The logo is three short stretches of track in the agents' colours.
		logo := ""
		for _, ln := range a.sc.Lines[:3] {
			logo += fgSeq(ln.Color) + "━━"
		}
		add("━━━━━━ Trackside", logo+" "+text+bold+"Trackside")
		add("Watch your AI agents run like trains.", faint+"Watch your AI agents run like trains.")
		add("", "")
		for i, item := range a.menuItems() {
			if i == a.sel {
				add("▸ "+item, fgSeq(a.sc.Lines[0].Color)+bold+"▸ "+text+item)
			} else {
				add("  "+item, faint+"  "+item)
			}
		}
		add("", "")
		hint := "↑↓ choose · enter open · t theme · q quit"
		add(hint, faint+hint)
	}

	card := th.StationFill
	if card == th.Paper { // on the dark theme, lift the card slightly off the map
		card = th.Paper.Mix(th.Label, 0.06)
	}
	bg, edge := bgSeq(card), fgSeq(th.Faint.Mix(card, 0.45))
	width := inner + 6 // border, two spaces of padding each side, border
	height := len(rows) + 4
	top := max(1, (a.mapRows-height)/2+1)
	left := max(1, (a.cols-width)/2+1)

	var out []label
	line := func(row int, plain, styled string) {
		out = append(out, label{row: row, col: left, width: width, text: bg + styled + "\x1b[22m", plain: plain})
	}
	rule := strings.Repeat("─", inner+4)
	blank := strings.Repeat(" ", inner+4)
	line(top, "╭"+rule+"╮", edge+"╭"+rule+"╮")
	line(top+1, "│"+blank+"│", edge+"│"+blank+"│")
	for i, r := range rows {
		pad := strings.Repeat(" ", max(0, inner-utf8.RuneCountInString(r[0])))
		line(top+2+i, "│  "+r[0]+pad+"  │", edge+"│  "+r[1]+"\x1b[22m"+bg+pad+edge+"  │")
	}
	line(top+2+len(rows), "│"+blank+"│", edge+"│"+blank+"│")
	line(top+3+len(rows), "╰"+rule+"╯", edge+"╰"+rule+"╯")
	return out
}

// overlay is the text drawn over the map on the current screen.
func (a *App) overlay(th Theme) []label {
	if a.screen == screenMap {
		var out []label
		if a.ty == nil { // otherwise the markers are images
			out = a.labels(th)
		}
		if a.chat.open {
			out = append(out, a.chatRows(th)...)
		}
		return append(out, a.askBar(th)...)
	}
	return append(a.panel(th), a.askBar(th)...)
}

// askBar is a question waiting for your y or n, along the top of any screen
// where the Conductor's drawer isn't showing it: a crew member waiting for
// you must never wait unseen.
func (a *App) askBar(th Theme) []label {
	if len(a.asks) == 0 || (a.screen == screenMap && a.chat.open) {
		return nil
	}
	q := a.asks[0]
	keys := "  y allow · n deny"
	if q.start {
		keys = "  y start · n no · c shows the task"
	}
	plain := " Needs you: " + q.title
	if n := utf8.RuneCountInString(plain + keys); n > a.cols {
		plain = string([]rune(plain)[:max(1, a.cols-utf8.RuneCountInString(keys)-1)]) + "…"
	}
	plain += keys
	pad := strings.Repeat(" ", max(0, a.cols-utf8.RuneCountInString(plain)))
	bg := bgSeq(th.Paper.Mix(alarm, 0.18))
	return []label{{row: 1, col: 1, width: utf8.RuneCountInString(plain + pad),
		text:  bg + fgSeq(alarm) + "\x1b[1m" + " Needs you: " + "\x1b[22m" + fgSeq(th.Label) + strings.TrimPrefix(plain, " Needs you: ") + pad,
		plain: plain + pad}}
}

// clearRows are the card asking before the live map is cleared.
func (a *App) clearRows(th Theme, width int) [][2]string {
	bold, faint, text := "\x1b[1m", fgSeq(th.Faint), fgSeq(th.Label)
	var rows [][2]string
	para := func(s, style string) {
		for _, l := range wrap(s, width) {
			rows = append(rows, [2]string{l, style + l})
		}
	}
	blank := func() { rows = append(rows, [2]string{"", ""}) }
	para("Clear the live map?", text+bold)
	blank()
	onMap, _ := a.live.Agents()
	if onMap == 0 {
		para("There are no agents on the live map.", text)
		blank()
		para("esc back", faint)
		return rows
	}
	agents := fmt.Sprintf("all %d agents", onMap)
	if onMap == 1 {
		agents = "the 1 agent"
	}
	para("Takes "+agents+" off the live map, disconnected ones included, and keeps them off when Trackside starts again.", text)
	blank()
	para("Hooks stay set up: an agent that's still running comes back the next time it does something.", faint)
	blank()
	para("y clear · esc cancel", faint)
	return rows
}

// clearKey handles a key on the card asking before the live map is
// cleared: only y clears.
func (a *App) clearKey(key string) (quit, relayout bool) {
	switch key {
	case "y":
		if onMap, _ := a.live.Agents(); onMap > 0 {
			a.clearLiveMap()
		}
		a.screen = screenMenu
		a.sc = a.backdrop() // the demo, now the live map is empty
		return false, true
	case "esc", "b", "n":
		a.screen = screenMenu
	}
	return false, false
}

// clearLiveMap takes every agent off the live map. It's written to the
// events file too, so they stay off when Trackside starts again (and any
// other Trackside window clears as well).
func (a *App) clearLiveMap() {
	e := Event{Time: time.Now(), Source: "trackside", Kind: KindClearMap}
	a.live.Apply(e)
	if err := AppendEvent(e); err != nil {
		debugf("clearing the live map: %v", err)
	}
}
