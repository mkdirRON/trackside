package main

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseKeys(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"\x1b[A", []string{"up"}},
		{"\x1b[B\x1b[B", []string{"down", "down"}},
		{"\x1bOA", []string{"up"}}, // arrow keys in "application" mode
		{"\x1b", []string{"esc"}},
		{"\r", []string{"enter"}},
		{"q", []string{"q"}},
		{"\x1b[?62;22c", nil},                  // a terminal reply, not a key
		{"\x1b_Gi=1;OK\x1b\\j", []string{"j"}}, // a graphics reply, then a key
	}
	for _, c := range cases {
		if got := parseKeys([]byte(c.in)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("parseKeys(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func newTestApp() *App {
	live, demo := NewScene(), NewScene()
	return &App{sc: demo, live: live, demo: demo, screen: screenMenu}
}

func TestMenuNavigation(t *testing.T) {
	a := newTestApp()
	if quit, relayout := a.menuKey("enter"); quit || !relayout || a.screen != screenMap || a.sc != a.live {
		t.Fatalf("Live map: quit=%v relayout=%v screen=%s", quit, relayout, a.screen)
	}
	a = newTestApp()
	a.menuKey("down")
	a.menuKey("enter")
	if a.screen != screenConnect {
		t.Fatalf("Connect an agent opened %s", a.screen)
	}
	a.menuKey("esc")
	if a.screen != screenMenu {
		t.Fatalf("esc from connect went to %s", a.screen)
	}
	a.menuKey("down")
	if quit, relayout := a.menuKey("enter"); quit || !relayout || a.sc != a.demo {
		t.Fatalf("Watch the demo: quit=%v relayout=%v", quit, relayout)
	}
	a = newTestApp()
	a.menuKey("up") // wraps to Quit
	if quit, _ := a.menuKey("enter"); !quit {
		t.Fatal("Quit didn't quit")
	}
}

func TestMenuCountsConnectedAgents(t *testing.T) {
	a := newTestApp()
	if got := a.menuItems()[0]; got != "Live map" {
		t.Fatalf("got %q", got)
	}
	a.live.Apply(Event{Source: "claude-code", Agent: "s", Kind: KindHello})
	a.live.Apply(Event{Source: "claude-code", Agent: "t", Kind: KindHello})
	if got := a.menuItems()[0]; got != "Live map · 2 agents connected" {
		t.Fatalf("got %q", got)
	}
}

// A terminal reply split across two reads must not leak keys: read alone,
// its tail looks like typing ("t" switches the theme, ESC opens the menu).
func TestSplitRepliesArentKeys(t *testing.T) {
	now := time.Now()
	for _, reads := range [][]string{
		{"\x1b[6;34;1", "5t"},          // cell size answer
		{"\x1b[?62;22;5", "2c"},        // device attributes
		{"\x1b_Gi=3", "1;OK\x1b\\"},    // graphics answer
		{"\x1b_Gi=31;OK\x1b", "\\"},    // ...cut just before its end
		{"\x1b", "[6;34;15t\x1b[?62c"}, // cut right after ESC
		{"\x1b[6;34;15t\x1b[?6", "2;22c", "", "\x1b_G", "i=1;OK\x1b\\"},
	} {
		var ks keyStream
		var keys []string
		for _, r := range reads {
			keys = append(keys, ks.feed([]byte(r), now)...)
		}
		keys = append(keys, ks.flush(now.Add(time.Second))...)
		if len(keys) != 0 {
			t.Errorf("%q leaked keys %q", reads, keys)
		}
	}
}

func TestKeyStream(t *testing.T) {
	now := time.Now()
	var ks keyStream
	// An arrow key split after its ESC is still an arrow.
	if k := ks.feed([]byte("\x1b"), now); len(k) != 0 {
		t.Fatalf("ESC alone shouldn't count yet: %q", k)
	}
	if k := ks.feed([]byte("[A"), now); !reflect.DeepEqual(k, []string{"up"}) {
		t.Fatalf("split arrow: %q", k)
	}
	// A lone ESC is the Esc key, once nothing follows it for a moment.
	ks.feed([]byte("\x1b"), now)
	if k := ks.flush(now.Add(10 * time.Millisecond)); len(k) != 0 {
		t.Fatalf("Esc came through too soon: %q", k)
	}
	if k := ks.flush(now.Add(100 * time.Millisecond)); !reflect.DeepEqual(k, []string{"esc"}) {
		t.Fatalf("lone ESC: %q", k)
	}
	// Ordinary typing goes straight through.
	if k := ks.feed([]byte("q"), now); !reflect.DeepEqual(k, []string{"q"}) {
		t.Fatalf("typing: %q", k)
	}
}

// Display on the menu switches between pixels and braille, but only when
// the terminal can show images.
func TestDisplayItem(t *testing.T) {
	a := newTestApp()
	a.mode, a.canPixel = "pixel", true
	a.sel = 3
	if items := a.menuItems(); !strings.HasPrefix(items[3], "Display: pixels") {
		t.Fatalf("item 4 is %q", items[3])
	}
	if quit, relayout := a.menuKey("enter"); quit || !relayout || a.mode != "braille" {
		t.Fatalf("enter on Display: quit=%v relayout=%v mode=%s", quit, relayout, a.mode)
	}
	a.menuKey("4")
	if a.mode != "pixel" {
		t.Fatalf("4 should switch back to pixels, mode=%s", a.mode)
	}
	if quit, _ := a.menuKey("5"); !quit {
		t.Fatal("5 is Quit")
	}

	b := newTestApp()
	b.mode, b.canPixel = "braille", false
	b.sel = 3
	if _, relayout := b.menuKey("enter"); relayout || b.mode != "braille" {
		t.Fatal("without image support, Display can't switch to pixels")
	}
	if !strings.Contains(b.menuItems()[3], "no image support") {
		t.Errorf("item 4 should say why: %q", b.menuItems()[3])
	}
}

// With no agent set up at launch, connecting one comes first on the menu;
// the keys and enter follow the order shown.
func TestMenuOffersToConnectFirst(t *testing.T) {
	isolateHome(t)
	a := newTestApp()
	a.connectFirst = true
	if items := a.menuItems(); items[0] != "Connect an agent" || !strings.HasPrefix(items[1], "Live map") {
		t.Fatalf("menu: %q", items)
	}
	if a.menuKey("enter"); a.screen != screenConnect {
		t.Fatalf("enter on the first item opened %s", a.screen)
	}
	a.screen = screenMenu
	if _, relayout := a.menuKey("2"); !relayout || a.screen != screenMap || a.sc != a.live {
		t.Errorf("2 should open the live map: screen %s", a.screen)
	}
}
