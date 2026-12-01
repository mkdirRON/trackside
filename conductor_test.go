package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

type nopCloser struct{ *bytes.Buffer }

func (nopCloser) Close() error { return nil }

// The brain's output (Claude Code's stream-json, as captured from a real
// run) becomes the chat: streamed text, the finished reply, the plan's
// limit, errors, and the brain stopping.
func TestConductorReadsTheBrain(t *testing.T) {
	var c conductor
	c.busy = true
	for _, line := range []string{
		`{"type":"system","subtype":"init","tools":["mcp__trackside__agents"]}`,
		`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","unifiedWindows":{"five_hour":{"utilization":0.4},"seven_day":{"utilization":0.05}}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":""}}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"mcp__trackside__agents","input":{}}]}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"M planner is"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" waiting."}}}`,
	} {
		if ev, ok := parseBrainLine([]byte(line)); ok {
			c.heard(ev)
		}
	}
	if c.partial != "M planner is waiting." || !c.usedNow || c.used != 0.4 || len(c.lines) != 0 {
		t.Fatalf("partial %q, used %v %v, lines %v", c.partial, c.usedNow, c.used, c.lines)
	}
	for _, line := range []string{
		`{"type":"assistant","message":{"content":[{"type":"text","text":"M planner is waiting."}]}}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"M planner is waiting."}`,
	} {
		ev, _ := parseBrainLine([]byte(line))
		c.heard(ev)
	}
	if c.busy || c.partial != "" || len(c.lines) != 1 || c.lines[0] != (chatLine{"conductor", "M planner is waiting."}) {
		t.Fatalf("after the reply: busy %v, partial %q, lines %v", c.busy, c.partial, c.lines)
	}
	ev, _ := parseBrainLine([]byte(`{"type":"result","subtype":"error_during_execution","is_error":true,"result":""}`))
	c.heard(ev)
	c.heard(brainEvent{exited: true, used: -1})
	if n := len(c.lines); n != 3 || !strings.Contains(c.lines[1].text, "error_during_execution") || !strings.Contains(c.lines[2].text, "stopped") {
		t.Errorf("errors: %v", c.lines)
	}
}

// Typing in the drawer: every key is text (even q and t), accents and the
// curly quotes dictation inserts included; backspace, esc and enter work;
// enter sends the brain one stream-json user message.
func TestConductorTyping(t *testing.T) {
	a := newTestApp()
	a.screen, a.sc, a.cols, a.mapRows = screenMap, a.demo, 100, 26
	if a.handleKey("c"); a.chat.open {
		t.Fatal("c shouldn't open the Conductor on the demo: it sees the live map")
	}
	a.sc = a.live
	if a.handleKey("c"); !a.chat.open {
		t.Fatal("c should open the drawer on the live map")
	}
	var keys []string
	var ks keyStream
	for _, chunk := range []string{"q t", "\xc3", "\xa9 it’s", "x\x7f"} { // é split across two reads
		keys = append(keys, ks.feed([]byte(chunk), time.Now())...)
	}
	for _, k := range keys {
		if quit, _ := a.handleKey(k); quit {
			t.Fatalf("%q quit while typing", k)
		}
	}
	if got := string(a.chat.input); got != "q té it’s" {
		t.Fatalf("typed %q", got)
	}
	var sent bytes.Buffer
	a.chat.cmd, a.chat.stdin = &exec.Cmd{}, nopCloser{&sent} // a stand-in for the running brain
	a.handleKey("enter")
	var msg struct {
		Type    string
		Message struct {
			Role    string
			Content []struct{ Type, Text string }
		}
	}
	if err := json.Unmarshal(sent.Bytes(), &msg); err != nil || msg.Type != "user" || msg.Message.Content[0].Text != "q té it’s" {
		t.Fatalf("sent %q (%v)", sent.String(), err)
	}
	if !a.chat.busy || len(a.chat.input) != 0 || a.chat.lines[0].who != "you" {
		t.Errorf("after sending: busy %v, input %q, lines %v", a.chat.busy, string(a.chat.input), a.chat.lines)
	}
	sent.Reset()
	a.chat.input = []rune("again")
	if a.handleKey("enter"); sent.Len() != 0 {
		t.Error("a second message shouldn't go while the first is being answered")
	}
	if a.handleKey("esc"); a.chat.open {
		t.Error("esc should close the drawer")
	}
}

// The drawer fills the map's height down its right side, and every row fits
// its width, with long messages wrapped and a long input showing its end.
func TestConductorDrawerFits(t *testing.T) {
	a := newTestApp()
	a.screen, a.sc, a.cols, a.rows, a.mapRows = screenMap, a.demo, 100, 34, 30 // the narrowest drawer
	a.chat.open, a.chat.busy, a.chat.usedNow, a.chat.used = true, true, true, 1
	a.chat.lines = []chatLine{{"you", "who needs approval?"}, {"conductor", strings.Repeat("Z reviewer is waiting for you to approve a command. ", 12)}}
	a.chat.input = []rune(strings.Repeat("a long question that keeps going ", 4))
	rows := a.chatRows(themes["cyber"])
	if len(rows) != a.mapRows {
		t.Fatalf("%d rows, want %d", len(rows), a.mapRows)
	}
	for _, l := range rows {
		if n := utf8.RuneCountInString(l.plain); n != l.width || l.col+l.width-1 != a.cols {
			t.Errorf("row %d: %d wide at column %d: %q", l.row, n, l.col, l.plain)
		}
	}
	if last := rows[len(rows)-2].plain; !strings.Contains(last, "…") || !strings.Contains(last, "keeps going") {
		t.Errorf("the input row should show the end of a long message: %q", last)
	}
}

// The real brain, end to end: only with TRACKSIDE_LIVE=1, because it uses
// your Claude plan. It asks one question and waits for the answer.
func TestConductorLive(t *testing.T) {
	if os.Getenv("TRACKSIDE_LIVE") != "1" {
		t.Skip("set TRACKSIDE_LIVE=1 to ask the real Conductor (uses your Claude plan)")
	}
	c := conductor{self: "./trackside"} // go build -o trackside . first: in a test, this program is the test binary
	if abs, err := filepath.Abs(c.self); err == nil {
		c.self = abs
	}
	c.send("Which agents are on my live map? One short sentence.")
	defer c.stop()
	deadline := time.After(90 * time.Second)
	for c.busy {
		select {
		case ev := <-c.events:
			c.heard(ev)
		case <-deadline:
			t.Fatal("no answer in 90 seconds")
		}
	}
	t.Logf("plan used: %v %.0f%%", c.usedNow, c.used*100)
	for _, l := range c.lines {
		t.Logf("%s: %s", l.who, l.text)
	}
	if len(c.lines) < 2 || c.lines[len(c.lines)-1].who != "conductor" {
		t.Errorf("no answer: %v", c.lines)
	}
}
