package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Codex support. Codex's hooks work much like Claude Code's: it runs a
// command on each event and passes JSON on stdin. The adapter follows the
// same rules as Claude's (see claudeHook): it prints nothing, always exits 0,
// and records only a tool name and a short label.
//
// Codex keeps user-wide hooks in ~/.codex/hooks.json (or $CODEX_HOME) and
// won't run a new or changed hook until the user trusts it with /hooks.

// The Codex hook events Trackside listens to. Codex has more (model requests,
// compaction, subagents), but they say nothing the map shows, and each hook
// costs Codex a shell.
var codexEvents = []string{
	"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse",
	"PermissionRequest", "Stop", "Interrupt", "SessionEnd",
}

var codexAgent = hookAgent{
	name: "codex", product: "Codex", short: "Codex", source: "codex", command: "codex",
	events: codexEvents, entry: codexHookEntry,
	userFile:    func(home string) string { return filepath.Join(codexHome(home), "hooks.json") },
	projectFile: func(dir string) string { return filepath.Join(dir, ".codex", "hooks.json") },
	projectHelp: "add the hooks to this project only (its .codex/hooks.json; Codex reads it only in a trusted project) instead of every project",
	after: "Now open Codex and run /hooks to review and trust Trackside's hooks —\n" +
		"Codex skips new hooks until you do. Then each Codex session appears in Trackside as a new line.",
}

func codexHome(home string) string {
	if d := os.Getenv("CODEX_HOME"); d != "" {
		return d
	}
	return filepath.Join(home, ".codex")
}

// codexHookEntry is one matcher group (no matcher: every tool) holding
// Trackside's handler. Everything runs in the background except SessionEnd,
// which Codex always runs in place and allows at most 3 seconds — plenty to
// append one line. Interrupt has the same 3-second limit.
func codexHookEntry(bin, event string) map[string]any {
	h := map[string]any{"type": "command", "command": "'" + bin + "' hook codex", "timeout": 10, "async": true}
	switch event {
	case "SessionEnd":
		h = map[string]any{"type": "command", "command": h["command"], "timeout": 3}
	case "Interrupt":
		h["timeout"] = 3
	}
	return map[string]any{"hooks": []any{h}}
}

// codexTOMLNote warns when config.toml beside the hooks file also defines
// hooks: Codex loads both and complains at startup. It looks only at table
// headers, never at anything else in the file. [hooks.state] doesn't count:
// that's where Codex records which hooks the user has trusted.
func codexTOMLNote(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	header := regexp.MustCompile(`^\s*\[\[?\s*hooks\s*(?:\.\s*"?([A-Za-z_]+))?\s*[.\]]`)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if m := header.FindStringSubmatch(sc.Text()); m != nil && m[1] != "state" {
			return path + " also defines hooks; Codex loads both and warns about it at startup."
		}
	}
	return ""
}

// codexHook is what Codex runs on each hook event (trackside hook codex).
func codexHook(stdin io.Reader) {
	defer func() { recover() }()
	data, _ := io.ReadAll(io.LimitReader(stdin, 8<<20))
	var p map[string]any
	if json.Unmarshal(data, &p) != nil {
		return
	}
	e, ok := codexEvent(p, time.Now())
	if ok {
		e.PID = agentPID()
		AppendEvent(e)
	}
	if os.Getenv("TRACKSIDE_DEBUG") == "1" {
		logKeys(p, e.PID)
	}
}

// codexEvent translates one Codex hook payload into a Trackside event.
func codexEvent(p map[string]any, now time.Time) (Event, bool) {
	e := Event{Time: now, Source: "codex", Agent: str(p, "session_id"), Name: codexName(p)}
	if e.Agent == "" {
		return e, false
	}
	switch str(p, "hook_event_name") {
	case "SessionStart":
		e.Kind, e.Reason = KindHello, str(p, "source")
	case "UserPromptSubmit":
		e.Kind = KindPrompt
	case "PreToolUse":
		e.Kind, e.Label = KindStep, codexToolLabel(str(p, "tool_name"), p["tool_input"])
	case "PostToolUse":
		e.Kind = KindStepDone
	case "PermissionRequest":
		e.Kind = KindHeld
	case "Stop":
		e.Kind = KindRest
	case "Interrupt": // Esc: the turn was cut short
		e.Kind, e.Reason = KindStepDone, "interrupt"
	case "SessionEnd":
		e.Kind, e.Reason = KindBye, str(p, "reason")
	default:
		return e, false
	}
	return e, true
}

// codexName is what the map calls a Codex session: the folder it runs in.
func codexName(p map[string]any) string {
	name := filepath.Base(str(p, "cwd"))
	if name == "." || name == "/" || name == "" {
		name = "codex"
	}
	return clip(name, 20)
}

// codexToolLabel is a short, safe description of a Codex tool call: a
// command's first word, the names of the files a patch touches, or an MCP
// server and tool. Codex sends whole commands and whole patches; nothing
// beyond these words is kept.
func codexToolLabel(tool string, input any) string {
	in, _ := input.(map[string]any)
	switch tool {
	case "Bash":
		return toolLabel("Bash", map[string]any{"command": shellLine(in["command"])})
	case "apply_patch":
		files := patchFiles(str(in, "command"))
		switch {
		case len(files) == 0:
			return "Edit"
		case len(files) == 1:
			return clip("Edit · "+files[0], 24)
		default:
			return clip("Edit · "+files[0]+" +"+strconv.Itoa(len(files)-1), 24)
		}
	}
	return toolLabel(tool, nil) // MCP tools become "server · tool"; anything else, just its name
}

// shellLine is the command line in a shell tool's input: a string, or a list
// like ["bash", "-lc", "go test ./..."] whose script is the part that matters.
func shellLine(v any) string {
	switch c := v.(type) {
	case string:
		return c
	case []any:
		var words []string
		for _, w := range c {
			if s, ok := w.(string); ok {
				words = append(words, s)
			}
		}
		for i, w := range words {
			if (w == "-c" || w == "-lc") && i+1 < len(words) {
				return words[i+1]
			}
		}
		return strings.Join(words, " ")
	}
	return ""
}

var patchFile = regexp.MustCompile(`(?m)^\*\*\* (?:Add|Update|Delete) File: (.+)$`)

// patchFiles is the base name of every file a patch touches, in order.
func patchFiles(patch string) []string {
	var out []string
	for _, m := range patchFile.FindAllStringSubmatch(patch, -1) {
		out = append(out, filepath.Base(strings.TrimSpace(m[1])))
	}
	return out
}
