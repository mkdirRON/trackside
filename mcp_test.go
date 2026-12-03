package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The MCP server answers the brain's handshake, lists its two tools, and
// describes the live map exactly as the app shows it: same agents, same
// line letters, labels only.
func TestMCPServer(t *testing.T) {
	isolateHome(t)
	now := time.Now()
	add := func(agent, name, kind, label string, at time.Duration) Event {
		e := Event{Time: now.Add(at), Source: "claude-code", Agent: agent, Name: name, Kind: kind, Label: label}
		if err := AppendEvent(e); err != nil {
			t.Fatal(err)
		}
		return e
	}
	// Before Trackside opened: a session that ended. As the app launches it
	// drops that one, so the next agent may take its line.
	add("old", "gone", KindHello, "", -3*time.Minute)
	add("old", "gone", KindBye, "", -2*time.Minute)
	live := NewScene()
	_, recent := OpenTail(eventsPath(), 12*time.Hour)
	for _, e := range recent {
		live.Apply(e)
	}
	live.CheckAlive(now, alive)
	live.DropLost()
	// After it opened: planner arrives and works.
	for i, e := range []Event{
		add("s1", "planner", KindHello, "", 0),
		add("s1", "planner", KindPrompt, "", time.Second),
		add("s1", "planner", KindStep, "Edit · main.go", 2*time.Second),
		add("s1", "planner", KindHeld, "", 3*time.Second),
	} {
		_ = i
		live.Apply(e)
	}
	app := &App{live: live}
	app.publishLive()
	letter := ""
	for _, tr := range live.Trains {
		if tr.Agent != nil && tr.Agent.Name == "planner" {
			letter = tr.Line.Code
		}
	}

	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"agents","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"activity","arguments":{"agent":"` + letter + `"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"activity","arguments":{"agent":"gone"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"no/such"}`,
	}, "\n")
	var out bytes.Buffer
	if err := serveMCP(strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 6 { // the notification gets no answer
		t.Fatalf("want 6 answers, got %d:\n%s", len(lines), out.String())
	}
	text := func(i int) (string, bool) {
		var r struct {
			Result struct {
				Content []struct{ Text string } `json:"content"`
				IsError bool                    `json:"isError"`
			} `json:"result"`
		}
		json.Unmarshal([]byte(lines[i]), &r)
		if len(r.Result.Content) == 0 {
			return "", false
		}
		return r.Result.Content[0].Text, r.Result.IsError
	}
	if !strings.Contains(lines[0], `"protocolVersion":"2025-06-18"`) || !strings.Contains(lines[1], `"activity"`) {
		t.Errorf("handshake or tool list: %s / %s", lines[0], lines[1])
	}
	if s, _ := text(2); !strings.HasPrefix(s, letter+" planner · Claude Code · needs you for ") || !strings.HasSuffix(s, " · last step: Edit · main.go\n") || strings.Count(s, "\n") != 1 {
		t.Errorf("agents should match the map on screen (planner on line %s): %q", letter, s)
	}
	if s, _ := text(3); !strings.HasPrefix(s, letter+" planner") || !strings.Contains(s, "given work") ||
		!strings.Contains(s, "step: Edit · main.go") || !strings.Contains(s, "waiting for approval") {
		t.Errorf("activity: %q", s)
	}
	if _, isErr := text(4); !isErr {
		t.Error("a session the map dropped shouldn't be found")
	}
	if !strings.Contains(lines[5], `"error"`) {
		t.Errorf("an unknown method should be an error: %s", lines[5])
	}
}

// The tools only read: even a full events file is never set aside by them.
func TestMCPToolsNeverRotateTheEventsFile(t *testing.T) {
	isolateHome(t)
	e, _ := json.Marshal(Event{Time: time.Now(), Source: "claude-code", Agent: "s1", Name: "planner", Kind: KindStep, Label: "Read · a.go"})
	big := bytes.Repeat(append(e, '\n'), maxEventsFile/len(e)+10)
	if err := os.MkdirAll(dataDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(eventsPath(), big, 0o600); err != nil {
		t.Fatal(err)
	}
	live := NewScene()
	live.Apply(Event{Time: time.Now(), Source: "claude-code", Agent: "s1", Name: "planner", Kind: KindHello})
	(&App{live: live}).publishLive()
	first, err := mcpCall("activity", map[string]string{"agent": "planner"}, time.Now())
	second, _ := mcpCall("activity", map[string]string{"agent": "planner"}, time.Now())
	if err != nil || first != second || !strings.Contains(first, "Read · a.go") {
		t.Errorf("two calls differ, or found nothing: %v\n%q\n%q", err, first, second)
	}
	if _, err := os.Stat(eventsPath() + ".1"); err == nil {
		t.Error("a tool set the events file aside")
	}
}

// Each window keeps its own live map file, and the brain's tools read the
// one they're given: two windows can give an agent different letters.
func TestLiveFilePerWindow(t *testing.T) {
	isolateHome(t)
	if !strings.Contains(livePath(), fmt.Sprintf("live-%d.json", os.Getpid())) {
		t.Errorf("this window's file: %s", livePath())
	}
	other := filepath.Join(t.TempDir(), "other-window.json")
	b, _ := json.Marshal([]liveAgent{{Line: "T", Name: "elsewhere", Source: "claude-code", State: "working", Since: time.Now()}})
	os.WriteFile(other, b, 0o600)
	t.Setenv("TRACKSIDE_LIVE", other)
	if out, err := mcpCall("agents", nil, time.Now()); err != nil || !strings.HasPrefix(out, "T elsewhere") {
		t.Errorf("the tools should read the file they're given: %q %v", out, err)
	}
}
