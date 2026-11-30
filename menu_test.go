package main

import (
	"reflect"
	"testing"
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
