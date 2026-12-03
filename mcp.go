package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// trackside mcp is a small MCP server: the tools the Conductor's brain (a
// Claude Code session Trackside runs in the background) uses to see the
// live map. MCP is JSON-RPC 2.0, one message per line on stdin and stdout.
// Its looking tools read what the running app shows (live.json) and the
// events file; its crew tools ask the app that started the brain, through
// that app's socket (crew.go).

type rpcMsg struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// crewTools are the tools that reach the app that started the brain.
var crewTools = map[string]bool{"start_crew": true, "crew": true, "crew_result": true, "stop_crew": true}

var mcpTools = []map[string]any{
	{
		"name":        "start_crew",
		"description": "Ask the person to start a crew member: an agent that does one task in its own git worktree of a repo. Returns at once; the person confirms on screen, and the crew tool shows their answer.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"folder": map[string]any{"type": "string", "description": "the repo's folder, as a full path"},
				"name":   map[string]any{"type": "string", "description": "a short name: lowercase letters, digits and dashes"},
				"task":   map[string]any{"type": "string", "description": "the task, complete enough to do without asking questions"},
				"agent":  map[string]any{"type": "string", "description": "which agent to use (default claude; the crew tool lists them)"},
			},
			"required": []string{"folder", "name", "task"},
		},
	},
	{
		"name":        "crew",
		"description": "The crew members and how each stands, and which agents can be started.",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
	},
	{
		"name":        "crew_result",
		"description": "A finished crew member's summary, its commits, anything it left uncommitted, and its worktree.",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}}, "required": []string{"name"}},
	},
	{
		"name":        "stop_crew",
		"description": "Stop a crew member. Its worktree and branch are kept.",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}}, "required": []string{"name"}},
	},
	{
		"name": "agents",
		"description": "Every agent on Trackside's live map: its line letter, its name (the folder it works in), " +
			"which tool it is (Claude Code or Codex), its state (resting, working, needs you, disconnected), " +
			"for how long, and its last step.",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
	},
	{
		"name": "activity",
		"description": "One agent's recent activity, oldest first: when it was given work, each step (a tool and a short " +
			"label such as \"Edit · main.go\"), when it waited for approval, and when it rested. Only labels are " +
			"recorded, never prompts, commands, file contents or replies.",
		"inputSchema": map[string]any{
			"type":       "object",
			"properties": map[string]any{"agent": map[string]any{"type": "string", "description": "the agent's line letter (such as M) or its name"}},
			"required":   []string{"agent"},
		},
	},
}

// serveMCP answers MCP requests from in until it closes.
func serveMCP(in io.Reader, out io.Writer) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	enc := json.NewEncoder(out) // one message per line
	for sc.Scan() {
		var m rpcMsg
		if json.Unmarshal(sc.Bytes(), &m) != nil || len(m.ID) == 0 {
			continue // a notification: nothing to answer
		}
		resp := map[string]any{"jsonrpc": "2.0", "id": m.ID}
		if result, ok := mcpHandle(m, time.Now()); ok {
			resp["result"] = result
		} else {
			resp["error"] = map[string]any{"code": -32601, "message": "unknown method " + m.Method}
		}
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return sc.Err()
}

func mcpHandle(m rpcMsg, now time.Time) (any, bool) {
	switch m.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(m.Params, &p)
		if p.ProtocolVersion == "" {
			p.ProtocolVersion = "2025-06-18"
		}
		return map[string]any{"protocolVersion": p.ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]any{"name": "trackside", "version": "1"}}, true
	case "ping":
		return map[string]any{}, true
	case "tools/list":
		return map[string]any{"tools": mcpTools}, true
	case "tools/call":
		var p struct {
			Name      string            `json:"name"`
			Arguments map[string]string `json:"arguments"`
		}
		json.Unmarshal(m.Params, &p)
		text, err := mcpCall(p.Name, p.Arguments, now)
		res := map[string]any{"content": []map[string]any{{"type": "text", "text": text}}}
		if err != nil {
			res["content"], res["isError"] = []map[string]any{{"type": "text", "text": err.Error()}}, true
		}
		return res, true
	}
	return nil, false
}

// liveAgent is one agent as the live map shows it. The running app writes
// them to live.json whenever the map changes, and the tools read that, so
// the Conductor sees exactly what's on screen: replaying the events file
// can't know which sessions the app dropped when it launched, and could give
// agents other line letters.
type liveAgent struct {
	Line     string    `json:"line"`
	Name     string    `json:"name"`
	Source   string    `json:"source"`
	State    string    `json:"state"`
	Since    time.Time `json:"since"`
	LastStep string    `json:"last_step,omitempty"`
	Key      string    `json:"key"`
}

// livePath is this window's live map file. Each window has its own (two
// windows opened at different times can give an agent different letters);
// the brain's tools are told which through TRACKSIDE_LIVE.
func livePath() string {
	if p := os.Getenv("TRACKSIDE_LIVE"); p != "" {
		return p
	}
	return filepath.Join(dataDir(), fmt.Sprintf("live-%d.json", os.Getpid()))
}

func liveAgents(sc *Scene) []liveAgent {
	out := []liveAgent{}
	for _, t := range sc.Trains {
		if a := t.Agent; a != nil {
			out = append(out, liveAgent{t.Line.Code, a.Name, a.Source, a.State, a.Since, a.LastStep, a.Key})
		}
	}
	return out
}

// publishLive writes what the live map shows to live.json, if it changed.
func (a *App) publishLive() {
	b, _ := json.Marshal(liveAgents(a.live))
	if bytes.Equal(b, a.published) {
		return
	}
	if err := writeAtomic(livePath(), b); err == nil {
		a.published = b
	}
}

// mcpCall runs one tool on the live map as the app shows it now.
func mcpCall(name string, args map[string]string, now time.Time) (string, error) {
	if crewTools[name] {
		return callCrew(name, args)
	}
	data, err := os.ReadFile(livePath())
	var agents []liveAgent
	if err == nil {
		err = json.Unmarshal(data, &agents)
	}
	if err != nil {
		return "", fmt.Errorf("can't see the live map (is Trackside running?): %v", err)
	}
	switch name {
	case "agents":
		var b strings.Builder
		for _, a := range agents {
			fmt.Fprintf(&b, "%s %s · %s · %s for %s", a.Line, a.Name, product(a.Source), a.State, ago(now, a.Since))
			if a.LastStep != "" {
				fmt.Fprintf(&b, " · last step: %s", a.LastStep)
			}
			b.WriteString("\n")
		}
		if b.Len() == 0 {
			return "No agents are on the live map.", nil
		}
		return b.String(), nil
	case "activity":
		want := strings.TrimSpace(args["agent"])
		var key, who string
		for _, a := range agents {
			if key == "" && (strings.EqualFold(a.Line, want) || strings.EqualFold(a.Name, want)) {
				key, who = a.Key, a.Line+" "+a.Name
			}
		}
		if key == "" {
			return "", fmt.Errorf("no agent %q on the live map", want)
		}
		recent, _ := recentEvents(eventsPath(), 12*time.Hour)
		var lines []string
		for _, e := range recent {
			if agentKey(e) != key {
				continue
			}
			what := map[string]string{KindHello: "connected", KindPrompt: "given work", KindHeld: "waiting for approval",
				KindRest: "resting", KindBye: "left", KindLost: "disconnected"}[e.Kind]
			if e.Kind == KindStep {
				what = "step: " + e.Label
			}
			if what != "" {
				lines = append(lines, e.Time.Local().Format("15:04:05")+" "+what)
			}
		}
		if len(lines) > 40 {
			lines = lines[len(lines)-40:]
		}
		return who + ", recent activity:\n" + strings.Join(lines, "\n"), nil
	}
	return "", fmt.Errorf("no tool %q", name)
}

// product names an event source for people.
func product(source string) string {
	switch source {
	case claudeAgent.source:
		return claudeAgent.product
	case codexAgent.source:
		return codexAgent.product
	}
	return source
}

// ago is a duration in a few words: "40s", "12m", "3h".
func ago(now, then time.Time) string {
	d := max(0, now.Sub(then)) // a clock a moment ahead shouldn't read "-2s"
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh", int(d.Hours()))
}
