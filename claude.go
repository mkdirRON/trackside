package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// claudeHook is what Claude Code runs on each hook event (trackside hook
// claude). It must never change what Claude does:
//   - it prints nothing — on some events stdout is added to Claude's context;
//   - it always exits 0, even on bad input or a panic;
//   - it records only a tool name and a short label (a file's base name, a
//     command's first word) — never prompts, commands, file contents or
//     Claude's replies.
func claudeHook(stdin io.Reader) {
	defer func() { recover() }()
	data, _ := io.ReadAll(io.LimitReader(stdin, 8<<20))
	var p map[string]any
	if json.Unmarshal(data, &p) != nil {
		return
	}
	e, ok := claudeEvent(p, time.Now())
	if ok {
		e.PID = agentPID()
		AppendEvent(e)
	}
	if os.Getenv("TRACKSIDE_DEBUG") == "1" {
		logKeys(p, e.PID)
	}
}

// claudeEvent translates one hook payload into a Trackside event.
func claudeEvent(p map[string]any, now time.Time) (Event, bool) {
	e := Event{Time: now, Source: "claude-code", Agent: str(p, "session_id"), Name: claudeName(p)}
	if e.Agent == "" {
		return e, false
	}
	switch str(p, "hook_event_name") {
	case "SessionStart":
		e.Kind, e.Reason = KindHello, str(p, "source")
	case "UserPromptSubmit":
		e.Kind = KindPrompt
	case "PreToolUse":
		e.Kind, e.Label = KindStep, toolLabel(str(p, "tool_name"), obj(p, "tool_input"))
	case "PostToolUse":
		e.Kind = KindStepDone
	case "PostToolUseFailure":
		e.Kind = KindStepDone
		if b, _ := p["is_interrupt"].(bool); b {
			e.Reason = "interrupt"
		}
	case "PermissionRequest":
		e.Kind = KindHeld
	case "Notification":
		switch str(p, "notification_type") {
		case "permission_prompt":
			e.Kind = KindHeld
		case "idle_prompt":
			e.Kind = KindRest
		default:
			return e, false
		}
	case "Stop", "StopFailure":
		e.Kind = KindRest
	case "SessionEnd":
		e.Kind, e.Reason = KindBye, str(p, "reason")
	default: // subagents, compaction, config changes...: nothing to show
		return e, false
	}
	return e, true
}

// claudeName is what the map calls a session: the folder it runs in. Not
// its title: Claude Code sends that with only some events (so the name would
// keep changing), and a title is a summary of what was said.
func claudeName(p map[string]any) string {
	dir := str(p, "cwd")
	if d := os.Getenv("CLAUDE_PROJECT_DIR"); d != "" {
		dir = d
	}
	name := filepath.Base(dir)
	if name == "." || name == "/" || name == "" {
		name = "claude"
	}
	return clip(name, 20)
}

// toolLabel is a short, safe description of a tool call: the tool, plus at
// most a base name, a host, or a command's first word.
func toolLabel(tool string, in map[string]any) string {
	detail := ""
	switch tool {
	case "Bash":
		for _, w := range strings.Fields(str(in, "command")) {
			if !strings.Contains(w, "=") { // skip FOO=bar prefixes
				detail = filepath.Base(w)
				break
			}
		}
	case "Edit", "MultiEdit", "Write", "Read":
		detail = filepath.Base(str(in, "file_path"))
	case "NotebookEdit":
		detail = filepath.Base(str(in, "notebook_path"))
	case "WebFetch":
		if u, err := url.Parse(str(in, "url")); err == nil {
			detail = u.Hostname()
		}
	case "Task", "Agent":
		detail = str(in, "subagent_type")
	default:
		if parts := strings.Split(tool, "__"); len(parts) == 3 && parts[0] == "mcp" {
			tool, detail = parts[1], parts[2]
		}
	}
	if detail == "" || detail == "." {
		return clip(tool, 24)
	}
	return clip(tool+" · "+detail, 24)
}

func str(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func obj(m map[string]any, k string) map[string]any {
	o, _ := m[k].(map[string]any)
	return o
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// agentPID finds the process of the agent that ran this hook: the parent,
// or the grandparent when a shell sits in between. Trackside checks that
// process to notice an agent that crashed or was closed without saying
// goodbye.
func agentPID() int {
	pid := os.Getppid()
	if ppid, comm, ok := parentInfo(pid); ok && ppid > 1 {
		switch strings.TrimPrefix(filepath.Base(comm), "-") {
		case "sh", "bash", "zsh", "dash", "fish":
			return ppid
		}
	}
	return pid
}

// logKeys records which fields a payload carried — names only, never values
// — and which process was taken to be the agent, so both can be checked
// against a real Claude Code. Turned on with TRACKSIDE_DEBUG=1.
func logKeys(p map[string]any, pid int) {
	keys := make([]string, 0, len(p))
	for k := range p {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parent := os.Getppid()
	grand, comm, _ := parentInfo(parent)
	_, gcomm, _ := parentInfo(grand)
	line := fmt.Sprintf("%s: %s\n  agent pid %d (hook's parent %d %q, its parent %d %q)\n",
		str(p, "hook_event_name"), strings.Join(keys, ", "), pid, parent, comm, grand, gcomm)
	os.MkdirAll(dataDir(), 0o700)
	if f, err := os.OpenFile(filepath.Join(dataDir(), "hook-keys.log"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600); err == nil {
		f.WriteString(line)
		f.Close()
	}
}
