package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// The Conductor, version one: a chat drawer on the map (c opens it), answered
// by a Claude Code session Trackside runs in the background, on your Claude
// plan. It can only look: its only tools are trackside mcp's agents and
// activity (see mcp.go), and it has no built-in tools at all, so it can't
// read files, edit them or run commands.

const conductorPrompt = `You are the Conductor in Trackside, a terminal app that shows the user's AI coding agents (Claude Code and Codex sessions) as lines on a subway map. The agents tool lists who is on the live map and the activity tool shows one agent's recent steps. Those tools record only labels (a tool name and a short label like "Edit · main.go"), never prompts, commands or replies, so don't guess what an agent was asked to do. You can't message or steer the user's own sessions.

You can also start a crew member: an agent of your own that does one task in its own git worktree (a separate copy of a repo, on its own branch), so the user's checkout is never touched. Start one only when the user asks for work to be done. start_crew needs the repo folder as a full path (ask the user if you don't know it), a short name (lowercase letters, digits, dashes) and the task, written so the agent can do it without asking questions; it may also name the agent (the crew tool lists which exist; claude is the default). Starting one only asks the user: they confirm on screen, so tell them that, and use the crew tool to see whether they said yes. One crew member at a time. A crew member may change files in its worktree without asking; anything else asks the user. When it's done, crew_result shows its summary and commits; tell the user its branch, and that merging it is up to them. stop_crew stops one.

Your replies appear in a narrow terminal panel: answer in a few short, plain sentences, with no markdown, lists or tables. Name agents by line letter and name, like "M planner".`

type chatLine struct{ who, text string } // who: "you", "conductor" or "note"

type conductor struct {
	open    bool
	lines   []chatLine
	input   []rune
	busy    bool    // waiting for a reply
	partial string  // the reply so far, as it streams in
	used    float64 // how much of the plan's five-hour limit is used, 0..1
	usedNow bool    // ...once a reply has said
	self    string  // the program the brain runs for Trackside's tools: this one, unless a test says
	sock    string  // this window's socket, for the brain's crew tools
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	events  chan brainEvent // from the brain's output; nil until it's started
}

// brainEvent is one thing the brain said, read from its output.
type brainEvent struct {
	delta  string  // more of the reply, as it's written
	text   string  // a finished message
	done   bool    // the reply is finished
	err    string  // ...and went wrong
	used   float64 // the plan's five-hour limit, 0..1 (-1: no news)
	exited bool    // the brain stopped
}

// parseBrainLine reads one line of the brain's output (Claude Code's
// stream-json).
func parseBrainLine(b []byte) (brainEvent, bool) {
	var m struct {
		Type  string `json:"type"`
		Event struct {
			Type  string `json:"type"`
			Delta struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"delta"`
		} `json:"event"`
		Message struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
		Subtype   string `json:"subtype"`
		IsError   bool   `json:"is_error"`
		Result    string `json:"result"`
		RateLimit struct {
			Windows map[string]struct {
				Utilization float64 `json:"utilization"`
			} `json:"unifiedWindows"`
		} `json:"rate_limit_info"`
	}
	if json.Unmarshal(b, &m) != nil {
		return brainEvent{}, false
	}
	ev := brainEvent{used: -1}
	switch m.Type {
	case "stream_event":
		if m.Event.Type != "content_block_delta" || m.Event.Delta.Type != "text_delta" {
			return ev, false
		}
		ev.delta = m.Event.Delta.Text
	case "assistant":
		for _, c := range m.Message.Content {
			if c.Type == "text" {
				ev.text += c.Text
			}
		}
		if ev.text == "" { // only a tool call
			return ev, false
		}
	case "result":
		ev.done = true
		if m.IsError {
			ev.err = m.Result
			if ev.err == "" {
				ev.err = m.Subtype
			}
		}
	case "rate_limit_event":
		w, ok := m.RateLimit.Windows["five_hour"]
		if !ok {
			return ev, false
		}
		ev.used = w.Utilization
	default:
		return ev, false
	}
	return ev, true
}

// start runs the brain: Claude Code in the background, with streaming JSON
// in and out, no built-in tools, only Trackside's MCP server, and none of
// your user settings (so your hooks don't run for it, and it doesn't show
// up on the map as an agent of its own).
func (c *conductor) start() error {
	self, err := c.self, error(nil)
	if self == "" {
		if self, err = os.Executable(); err != nil {
			return err
		}
	}
	mcp, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"trackside": map[string]any{
		"command": self, "args": []string{"mcp"}, "env": map[string]string{"TRACKSIDE_SOCKET": c.sock, "TRACKSIDE_LIVE": livePath()}}}})
	dir := filepath.Join(dataDir(), "conductor")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	cmd := exec.Command("claude", "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages", "--tools", "", "--mcp-config", string(mcp), "--strict-mcp-config",
		"--allowedTools", "mcp__trackside__agents mcp__trackside__activity mcp__trackside__start_crew mcp__trackside__crew mcp__trackside__crew_result mcp__trackside__stop_crew",
		"--setting-sources", "project,local",
		"--no-session-persistence", "--system-prompt", conductorPrompt)
	cmd.Dir = dir
	if log, err := os.OpenFile(filepath.Join(dataDir(), "conductor.log"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600); err == nil {
		cmd.Stderr = log
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	c.cmd, c.stdin, c.events = cmd, in, make(chan brainEvent, 256)
	go func(events chan<- brainEvent) {
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 64<<10), 16<<20)
		for sc.Scan() {
			if ev, ok := parseBrainLine(sc.Bytes()); ok {
				events <- ev
			}
		}
		cmd.Wait()
		events <- brainEvent{exited: true, used: -1}
	}(c.events)
	return nil
}

// stop ends the brain, if it's running.
func (c *conductor) stop() {
	if c.cmd != nil {
		c.stdin.Close()
		c.cmd.Process.Kill()
		c.cmd = nil
	}
}

// send gives the brain your message, starting it first if need be.
func (c *conductor) send(text string) {
	c.lines = append(c.lines, chatLine{"you", text})
	if c.cmd == nil {
		if err := c.start(); err != nil {
			c.lines = append(c.lines, chatLine{"note", "The Conductor couldn't start: " + err.Error() + ". It needs Claude Code (the claude command), signed in."})
			return
		}
	}
	msg, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user",
		"content": []map[string]any{{"type": "text", "text": text}}}})
	if _, err := c.stdin.Write(append(msg, '\n')); err != nil {
		c.lines = append(c.lines, chatLine{"note", "Couldn't reach the Conductor: " + err.Error()})
		return
	}
	c.busy = true
}

// heard takes in one thing the brain said.
func (c *conductor) heard(ev brainEvent) {
	switch {
	case ev.exited:
		c.cmd, c.busy, c.partial = nil, false, ""
		c.lines = append(c.lines, chatLine{"note", "The Conductor stopped. Send a message to start it again (details in ~/.trackside/conductor.log)."})
	case ev.used >= 0:
		c.used, c.usedNow = ev.used, true
	case ev.delta != "":
		c.partial += ev.delta
	case ev.text != "":
		c.lines, c.partial = append(c.lines, chatLine{"conductor", strings.TrimSpace(ev.text)}), ""
	case ev.done:
		c.busy, c.partial = false, ""
		if ev.err != "" {
			c.lines = append(c.lines, chatLine{"note", "That didn't work: " + ev.err})
		}
	}
}

// chatKey handles a key while the drawer is open: everything you type goes
// into the message. It reports whether to quit.
func (a *App) chatKey(key string) (quit bool) {
	c := &a.chat
	switch key {
	case "ctrl-c":
		return true
	case "esc":
		c.open = false
	case "enter":
		if text := strings.TrimSpace(string(c.input)); text != "" && !c.busy {
			if c.cmd == nil && a.listenCrew() == nil {
				c.sock = a.sock // the brain's crew tools reach this window through it
			}
			c.send(text)
			c.input = nil
		}
	case "backspace":
		if len(c.input) > 0 {
			c.input = c.input[:len(c.input)-1]
		}
	default:
		if r, n := utf8.DecodeRuneInString(key); n == len(key) && r >= ' ' {
			c.input = append(c.input, r)
		}
	}
	return false
}

// chatWidth is how many columns the drawer takes.
func (a *App) chatWidth() int { return max(34, min(56, a.cols/3)) }

// chatFits says whether the window has room for the drawer.
func (a *App) chatFits() bool { return a.chatWidth() <= a.cols-4 && a.mapRows >= 8 }

// chatRows is the drawer: a column down the right of the map, as labels.
func (a *App) chatRows(th Theme) []label {
	c := &a.chat
	width := a.chatWidth()
	if !a.chatFits() {
		c.open = false // the window shrank: close it rather than catch keys unseen
		return nil
	}
	inner := width - 3 // a border and a space on the left, a space on the right
	card := th.StationFill
	if card == th.Paper {
		card = th.Paper.Mix(th.Label, 0.06)
	}
	bg, edge := bgSeq(card), fgSeq(th.Faint.Mix(card, 0.45))
	text, faint, accent := fgSeq(th.Label), fgSeq(th.Faint), fgSeq(a.sc.Lines[0].Color)
	var rows [][2]string // plain, styled
	add := func(plain, styled string) { rows = append(rows, [2]string{plain, styled}) }

	var body [][2]string
	say := func(s, style string) {
		for _, l := range wrap(s, inner) {
			body = append(body, [2]string{l, style + l})
		}
	}
	for i, l := range c.lines {
		if i > 0 {
			body = append(body, [2]string{"", ""})
		}
		switch l.who {
		case "you":
			say("› "+l.text, faint)
		case "note":
			say(l.text, faint+"\x1b[3m")
		default:
			say(l.text, text)
		}
	}
	if c.partial != "" {
		body = append(body, [2]string{"", ""})
		say(c.partial, text)
	}
	if len(c.lines) == 0 {
		say("Ask about your agents (who needs approval, what has one been doing), or ask for work: a crew member does it in its own copy of a repo.", faint+"\x1b[3m")
	}

	add("Conductor", text+"\x1b[1m"+"Conductor")
	plan := "sees your live map"
	if c.usedNow {
		plan = fmt.Sprintf("live map · plan %d%% used", int(c.used*100+0.5))
	}
	add(plan, faint+plan)
	add("", "")
	// The foot: a question waiting for your y or n, or else what you're typing.
	var foot [][2]string
	if len(a.asks) > 0 {
		q, alarmCol := a.asks[0], fgSeq(alarm)
		for i, line := range q.lines {
			style := text
			if i == 0 {
				style = alarmCol + "\x1b[1m"
			}
			for _, l := range wrap(line, inner) {
				if len(foot) < a.mapRows/2 {
					foot = append(foot, [2]string{l, style + l})
				}
			}
		}
		keys := "y allow · n deny"
		if q.start {
			keys = "y start · n no"
		}
		if more := len(a.asks) - 1; more > 0 {
			keys += fmt.Sprintf(" · %d more", more)
		}
		foot = append(foot, [2]string{"", ""}, [2]string{keys, faint + keys})
	} else {
		status := ""
		if c.busy {
			status = "thinking " + spinner()
		}
		in := "> " + string(c.input)
		if n := utf8.RuneCountInString(in); n > inner-1 { // show the end of a long message
			in = "…" + string([]rune(in)[n-(inner-2):])
		}
		keys := "enter send · esc close"
		foot = [][2]string{{status, faint + status}, {in + "▏", text + in + accent + "▏"}, {keys, faint + keys}}
	}
	room := a.mapRows - len(rows) - len(foot) - 1 // a blank above the foot
	if len(body) > room {
		body = body[len(body)-max(0, room):]
	}
	rows = append(rows, body...)
	for len(rows) < a.mapRows-len(foot) {
		add("", "")
	}
	rows = append(rows, foot...)

	col := a.cols - width + 1
	var out []label
	for i, r := range rows {
		pad := strings.Repeat(" ", max(0, inner-utf8.RuneCountInString(r[0])))
		out = append(out, label{row: i + 1, col: col, width: width,
			text:  bg + edge + "│ " + r[1] + "\x1b[22m\x1b[23m" + bg + pad + " ",
			plain: "│ " + r[0] + pad + " "})
	}
	return out
}
