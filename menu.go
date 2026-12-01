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
	screenMap     = "map"
)

// menuItems are the choices on the menu; the first shows how many agents
// are connected.
func (a *App) menuItems() []string {
	live := "Live map"
	if a.live != nil {
		if _, n := a.live.Agents(); n == 1 {
			live = "Live map · 1 agent connected"
		} else if n > 1 {
			live = fmt.Sprintf("Live map · %d agents connected", n)
		}
	}
	return []string{live, "Connect an agent", "Watch the demo", a.displayItem(), "Quit"}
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
// Until a theme is picked, the theme follows: dark for pixels.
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
	if !a.themeSet {
		a.theme = defaultTheme(a.mode)
	}
	return true
}

// defaultTheme is the theme a display mode starts in, until one is picked:
// dark for pixels; braille stays light, as it always was.
func defaultTheme(mode string) string {
	if mode == "pixel" {
		return "cyber"
	}
	return "day"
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
		default:
			keys = append(keys, string(c))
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
	if a.screen == screenConnect {
		if key == "esc" || key == "enter" || key == "b" {
			a.screen = screenMenu
		}
		return false, false
	}
	n := len(a.menuItems())
	switch key {
	case "up", "k":
		a.sel = (a.sel + n - 1) % n
	case "down", "j":
		a.sel = (a.sel + 1) % n
	case "1", "2", "3", "4", "5":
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
	switch a.sel {
	case 0:
		a.screen, a.sc = screenMap, a.live
		return false, true
	case 1:
		a.screen = screenConnect
	case 2:
		a.screen, a.sc = screenMap, a.demo
		return false, true
	case 3:
		return false, a.switchDisplay()
	case 4:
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
		add("Connect an agent", text+bold+"Connect an agent")
		add("", "")
		for _, ag := range []struct {
			hookAgent
			source string
		}{{claudeAgent, "claude-code"}, {codexAgent, "codex"}} {
			status := ag.product + ": not set up yet"
			n := a.live.ConnectedFrom(ag.source)
			switch {
			case n > 0:
				status = fmt.Sprintf("%s: set up · %d connected", ag.product, n)
			case ag.installed() && ag.name == "codex": // in the file, but maybe not trusted yet
				status = "Codex: hooks added (trust them with /hooks)"
			case ag.installed():
				status = ag.product + ": set up"
			}
			add(status, fgSeq(a.sc.Lines[1].Color)+bold+status)
		}
		add("", "")
		for _, s := range []string{
			"1. In a terminal, in the Trackside folder, run",
			"     ./trackside setup claude   (or codex)",
			"   It shows the change to the agent's",
			"   settings and asks before saving it.",
			"2. Codex only: run /hooks in Codex and trust",
			"   Trackside's hooks.",
			"3. Start the agent in any folder. Each",
			"   session gets its own line on the map.",
		} {
			add(s, text+s)
		}
		add("", "")
		other := "Other CLI agents: trackside emit -help"
		add(other, faint+other)
		add("esc back · q quit", faint+"esc back · q quit")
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
		if a.ty != nil { // the markers are images
			return nil
		}
		return a.labels(th)
	}
	return a.panel(th)
}
