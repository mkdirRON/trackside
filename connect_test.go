package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// isolateHome points everything the Connect screen touches (agents'
// settings, Trackside's own folder, the PATH it looks for agents on) at a
// fresh temporary folder, so no test can change the real ones.
func isolateHome(t *testing.T) string {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("PATH", "")
	return home
}

func newConnectApp() *App {
	th := themes["cyber"]
	live, demo := NewScene(), NewScene()
	demo.ApplyTheme(th)
	a := &App{sc: demo, live: live, demo: demo, screen: screenMenu, theme: "cyber"}
	a.openConnect()
	return a
}

func claudeSettings(home string) string { return filepath.Join(home, ".claude", "settings.json") }

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func backups(t *testing.T, path string) []string {
	t.Helper()
	m, _ := filepath.Glob(path + ".trackside-backup-*")
	return m
}

// Connecting changes nothing until y, then adds the hooks with a backup,
// and waits for the agent's first signal.
func TestConnectSavesOnlyOnY(t *testing.T) {
	home := isolateHome(t)
	path := claudeSettings(home)
	writeFile(t, path, `{"model": "opus"}`)
	a := newConnectApp()

	a.connectKey("enter")
	if a.conn.step != stepConfirm {
		t.Fatalf("enter should show the confirm card, step %s", a.conn.step)
	}
	for _, key := range []string{"enter", "v", "v", "x"} {
		a.connectKey(key)
	}
	if b, _ := os.ReadFile(path); string(b) != `{"model": "opus"}` || len(backups(t, path)) > 0 {
		t.Fatalf("something was saved before y: %s", b)
	}
	a.connectKey("y")
	if a.conn.step != stepWaiting {
		t.Fatalf("after y: step %s (%s)", a.conn.step, a.conn.err)
	}
	b, _ := os.ReadFile(path)
	if !isOursFor(claudeAgent, b) || !strings.Contains(string(b), `"model"`) {
		t.Errorf("the hooks should be added and the rest kept: %s", b)
	}
	if bs := backups(t, path); len(bs) != 1 {
		t.Errorf("want one backup, got %v", bs)
	}
	if _, err := os.Stat(filepath.Join(home, ".trackside", "bin", "trackside")); err != nil {
		t.Errorf("Trackside's copy for the hooks wasn't put in place: %v", err)
	}
	if !a.conn.status[0].setUp {
		t.Error("the list should now say Claude Code is set up")
	}
}

// Saving reads the file again: a change the agent made while the card was
// open is kept, not overwritten.
func TestConnectRereadsTheFileOnSaving(t *testing.T) {
	home := isolateHome(t)
	path := claudeSettings(home)
	writeFile(t, path, `{"model": "opus"}`)
	a := newConnectApp()
	a.connectKey("enter")
	writeFile(t, path, `{"model": "opus", "theme": "dark"}`) // meanwhile
	a.connectKey("y")
	b, _ := os.ReadFile(path)
	if !isOursFor(claudeAgent, b) || !strings.Contains(string(b), `"theme"`) {
		t.Errorf("the newer setting was lost: %s", b)
	}
	bs := backups(t, path)
	if len(bs) != 1 {
		t.Fatalf("want one backup, got %v", bs)
	}
	if old, _ := os.ReadFile(bs[0]); !strings.Contains(string(old), `"theme"`) {
		t.Errorf("the backup should be the file as it was when saved: %s", old)
	}
}

// A settings file Trackside can't read safely is left exactly as it is,
// with no backup, and the card says what went wrong.
func TestConnectLeavesABrokenFileAlone(t *testing.T) {
	home := isolateHome(t)
	path := claudeSettings(home)
	const broken = `{"model": "opus",, }`
	writeFile(t, path, broken)
	a := newConnectApp()
	a.connectKey("enter")
	a.connectKey("y")
	if a.conn.step != stepFailed || a.conn.err == "" {
		t.Fatalf("step %s, error %q", a.conn.step, a.conn.err)
	}
	if strings.Contains(a.conn.err, home) {
		t.Errorf("the error should show ~, not the home folder: %s", a.conn.err)
	}
	if b, _ := os.ReadFile(path); string(b) != broken || len(backups(t, path)) > 0 {
		t.Errorf("the file was touched: %s", b)
	}
}

// Once set up, enter offers to refresh Trackside's copy and check it works;
// the settings file stays as it is.
func TestConnectWhenAlreadySetUp(t *testing.T) {
	home := isolateHome(t)
	path := claudeSettings(home)
	a := newConnectApp()
	a.connectKey("enter")
	a.connectKey("y")
	before, _ := os.ReadFile(path)
	n := len(backups(t, path))

	a.openConnect()
	a.connectKey("enter")
	if a.conn.step != stepConfirm || len(a.conn.plan.events) != 0 {
		t.Fatalf("step %s, %d events", a.conn.step, len(a.conn.plan.events))
	}
	a.connectKey("y")
	if a.conn.step != stepWaiting {
		t.Fatalf("step %s (%s)", a.conn.step, a.conn.err)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) || len(backups(t, path)) != n {
		t.Error("refreshing shouldn't change the settings file")
	}
}

// d disconnects, after y, with a backup.
func TestConnectDisconnects(t *testing.T) {
	home := isolateHome(t)
	path := claudeSettings(home)
	writeFile(t, path, `{"model": "opus"}`)
	a := newConnectApp()
	a.connectKey("enter")
	a.connectKey("y")
	a.openConnect()
	a.connectKey("d")
	if a.conn.step != stepConfirm || !a.conn.remove {
		t.Fatalf("d should ask first: step %s", a.conn.step)
	}
	a.connectKey("y")
	b, _ := os.ReadFile(path)
	if a.conn.step != stepRemoved || isOursFor(claudeAgent, b) || !strings.Contains(string(b), `"model"`) {
		t.Errorf("step %s, file %s", a.conn.step, b)
	}
	if a.conn.status[0].setUp {
		t.Error("the list should say Claude Code isn't set up")
	}
	a.openConnect()
	a.connectKey("down") // Codex, not set up: d does nothing
	a.connectKey("d")
	if a.conn.step != stepList {
		t.Errorf("d on an agent that isn't set up: step %s", a.conn.step)
	}
}

// The first signal from the agent just connected is noticed; one from
// another agent isn't. Enter then opens the live map.
func TestConnectHearsTheFirstSignal(t *testing.T) {
	isolateHome(t)
	a := newConnectApp()
	a.connectKey("enter")
	a.connectKey("y")
	for _, e := range []Event{
		{Source: "codex", Agent: "c1", Name: "elsewhere", Kind: KindHello},
		{Source: "claude-code", Agent: "s1", Name: "trackside-test", Kind: KindHello},
	} {
		a.live.Apply(e)
		a.heard(e)
		if e.Source == "codex" && a.conn.step != stepWaiting {
			t.Fatalf("a Codex signal shouldn't count for Claude Code: step %s", a.conn.step)
		}
	}
	if a.conn.step != stepHeard || !strings.HasPrefix(a.conn.heard, "trackside-test, on line ") {
		t.Fatalf("step %s, heard %q", a.conn.step, a.conn.heard)
	}
	if _, relayout := a.connectKey("enter"); !relayout || a.screen != screenMap || a.sc != a.live {
		t.Errorf("enter should open the live map: screen %s", a.screen)
	}
}

// Opening the map from the Connect screen points the agent out with a
// "connected" note, even when its session had been on the map for a while
// (an agent that was already set up and just checked).
func TestConnectPointsTheAgentOut(t *testing.T) {
	isolateHome(t)
	a := newConnectApp()
	e := Event{Time: time.Now().Add(-time.Hour), Source: "claude-code", Agent: "s1", Name: "old-session", Kind: KindHello}
	a.live.Apply(e)
	a.connectKey("enter")
	a.connectKey("y")
	later := Event{Time: time.Now(), Source: "claude-code", Agent: "s1", Kind: KindPrompt}
	a.live.Apply(later)
	a.heard(later)
	a.connectKey("enter")
	a.sc = a.live
	found := false
	for _, b := range a.boxEntries(themes["cyber"]) {
		if b.tag == "old-session" {
			found = true
			if b.note != "connected" {
				t.Errorf("the box should say connected, says %q", b.note)
			}
		}
	}
	if !found {
		t.Error("the agent isn't in the box")
	}
}

// Every card fits a 24-row window: 20 rows above the status box.
func TestConnectCardsFitASmallWindow(t *testing.T) {
	home := isolateHome(t)
	writeFile(t, filepath.Join(home, ".codex", "config.toml"), "[hooks]\n") // so Codex's note shows
	a := newConnectApp()
	const mapRows = 20
	check := func(name string) {
		t.Helper()
		if n := len(a.panel(themes["cyber"])); n > mapRows {
			t.Errorf("%s: the card is %d rows tall, more than %d", name, n, mapRows)
		}
	}
	for i := range connectAgents {
		for _, details := range []bool{false, true} {
			a.openConnect()
			a.conn.sel = i
			a.connectKey("enter")
			if details {
				a.connectKey("v")
			}
			if i == 1 && a.conn.note == "" {
				t.Fatal("Codex's note should show")
			}
			check(connectAgents[i].name + " confirm")
		}
		a.conn.err, a.conn.step = strings.Repeat("a-very-long-error-without-any-spaces-", 4), stepFailed
		check("failed")
		a.conn.step = stepWaiting
		check("waiting")
	}
}

// Every card, in every step, fits inside the card's border, even with a
// long error.
func TestConnectCardsFit(t *testing.T) {
	isolateHome(t)
	a := newConnectApp()
	a.screen = screenConnect
	th := themes["cyber"]
	check := func(name string) {
		t.Helper()
		for _, l := range a.panel(th) {
			if n := utf8.RuneCountInString(l.plain); n != l.width {
				t.Errorf("%s: a row is %d wide, the card %d: %q", name, n, l.width, l.plain)
			}
		}
	}
	check("list")
	for i := range connectAgents {
		a.openConnect()
		a.conn.sel = i
		a.connectKey("enter")
		check("confirm")
		a.connectKey("v")
		check("details")
		a.conn.step = stepWaiting
		check("waiting")
		a.conn.step, a.conn.heard = stepHeard, "a-folder-with-a-really-quite-long-name, on line M"
		check("heard")
		a.conn.step = stepRemoved
		check("removed")
		a.conn.err, a.conn.step = strings.Repeat("a-very-long-error-without-any-spaces-", 4), stepFailed
		check("failed")
	}
}

// cardFits checks the card on screen fits inside its border and a 24-row
// window.
func cardFits(t *testing.T, a *App, name string) {
	t.Helper()
	labels := a.panel(themes["cyber"])
	if len(labels) > 20 {
		t.Errorf("%s: the card is %d rows tall", name, len(labels))
	}
	for _, l := range labels {
		if n := utf8.RuneCountInString(l.plain); n != l.width {
			t.Errorf("%s: a row is %d wide, the card %d: %q", name, n, l.width, l.plain)
		}
	}
}

// Disconnect all takes the hooks out of every agent that's set up, after y,
// with a backup of each file.
func TestConnectDisconnectsAll(t *testing.T) {
	home := isolateHome(t)
	claude, codex := claudeSettings(home), filepath.Join(home, ".codex", "hooks.json")
	writeFile(t, claude, `{"model": "opus"}`)
	a := newConnectApp()
	for i := range connectAgents { // set both up
		a.openConnect()
		a.conn.sel = i
		a.connectKey("enter")
		a.connectKey("y")
	}
	a.openConnect()
	a.conn.sel = 0
	if a.listRows() != 3 {
		t.Fatalf("the list should offer Disconnect all: %d rows", a.listRows())
	}
	a.connectKey("down")
	a.connectKey("down")
	cardFits(t, a, "list")
	a.connectKey("enter")
	if a.conn.step != stepConfirm || !a.conn.all || len(a.conn.plans) != 2 {
		t.Fatalf("step %s, all %v, %d plans", a.conn.step, a.conn.all, len(a.conn.plans))
	}
	cardFits(t, a, "confirm all")
	if b, _ := os.ReadFile(claude); !isOursFor(claudeAgent, b) {
		t.Fatal("nothing should change before y")
	}
	a.connectKey("y")
	cardFits(t, a, "all removed")
	for _, path := range []string{claude, codex} {
		b, _ := os.ReadFile(path)
		if isOursFor(claudeAgent, b) || isOursFor(codexAgent, b) {
			t.Errorf("%s still has Trackside's hooks: %s", path, b)
		}
		if len(backups(t, path)) == 0 {
			t.Errorf("%s: no backup", path)
		}
	}
	if b, _ := os.ReadFile(claude); !strings.Contains(string(b), `"model"`) {
		t.Errorf("other settings should stay: %s", b)
	}
	if a.conn.step != stepRemoved || a.listRows() != 2 || a.conn.sel != 0 {
		t.Errorf("step %s, %d rows, row %d highlighted", a.conn.step, a.listRows(), a.conn.sel)
	}
}

// If one file can't be changed, the ones before it stay disconnected, the
// broken one is left exactly as it is, and the card says which is which.
func TestConnectDisconnectAllStopsAtABrokenFile(t *testing.T) {
	home := isolateHome(t)
	codex := filepath.Join(home, ".codex", "hooks.json")
	a := newConnectApp()
	for i := range connectAgents {
		a.openConnect()
		a.conn.sel = i
		a.connectKey("enter")
		a.connectKey("y")
	}
	a.openConnect()
	a.conn.sel = len(connectAgents)
	a.connectKey("enter")
	const broken = `{"hooks": [`
	writeFile(t, codex, broken) // meanwhile
	a.connectKey("y")
	if a.conn.step != stepFailed || !strings.Contains(a.conn.err, "Claude Code disconnected, but not Codex") {
		t.Fatalf("step %s, error %q", a.conn.step, a.conn.err)
	}
	cardFits(t, a, "failed")
	if b, _ := os.ReadFile(claudeSettings(home)); isOursFor(claudeAgent, b) {
		t.Error("Claude Code should be disconnected")
	}
	if b, _ := os.ReadFile(codex); string(b) != broken {
		t.Errorf("the broken file was touched: %s", b)
	}
}

// On launch, a newer build replaces the copy of Trackside the hooks run;
// an older one never does, and nothing happens while no hooks are set up.
func TestRefreshHookCopy(t *testing.T) {
	isolateHome(t)
	copyPath := installedBinary()
	if done, err := refreshHookCopy(); done || err != nil {
		t.Fatalf("with no hooks set up: %v, %v", done, err)
	}
	if _, err := os.Stat(copyPath); err == nil {
		t.Fatal("no copy should be made while no hooks are set up")
	}

	home, _ := os.UserHomeDir()
	p, err := planHooks(claudeAgent, claudeAgent.userFile(home), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.apply(); err != nil {
		t.Fatal(err)
	}
	self, _ := os.Executable()
	want, _ := os.ReadFile(self)

	// An old copy, from an earlier build: replaced.
	writeFile(t, copyPath, "an older build")
	past := time.Now().Add(-48 * time.Hour)
	os.Chtimes(copyPath, past, past)
	if done, err := refreshHookCopy(); !done || err != nil {
		t.Fatalf("an older copy should be replaced: %v, %v", done, err)
	}
	if got, _ := os.ReadFile(copyPath); !bytes.Equal(got, want) {
		t.Error("the copy isn't this build")
	}
	if done, _ := refreshHookCopy(); done {
		t.Error("an up-to-date copy shouldn't be replaced again")
	}

	// A copy newer than this build: left alone.
	writeFile(t, copyPath, "a newer build")
	future := time.Now().Add(48 * time.Hour)
	os.Chtimes(copyPath, future, future)
	if done, _ := refreshHookCopy(); done {
		t.Error("an older build replaced a newer copy")
	}
	if got, _ := os.ReadFile(copyPath); string(got) != "a newer build" {
		t.Error("the newer copy was changed")
	}
}
