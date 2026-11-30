package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// One payload per Codex event, shaped like Codex's published schemas, each
// carrying private text that must never reach the events file.
func TestCodexEvents(t *testing.T) {
	const common = `"session_id":"thr_1","cwd":"/Users/me/Projects/shop","transcript_path":"/x/rollout.jsonl","model":"gpt-x","permission_mode":"default","turn_id":"t1"`
	patch := `*** Begin Patch\n*** Update File: internal/secret/keys.go\n@@\n-old hunter2\n+new hunter2\n*** Add File: docs/private plan.md\n+top secret\n*** End Patch`
	cases := []struct {
		json         string
		kind, reason string
		label        string
		skip         bool
	}{
		{`{"hook_event_name":"SessionStart",` + common + `,"source":"startup"}`, KindHello, "startup", "", false},
		{`{"hook_event_name":"SessionStart",` + common + `,"source":"resume"}`, KindHello, "resume", "", false},
		{`{"hook_event_name":"UserPromptSubmit",` + common + `,"prompt":"secret plans"}`, KindPrompt, "", "", false},
		{`{"hook_event_name":"PreToolUse",` + common + `,"tool_name":"Bash","tool_use_id":"c1","tool_input":{"command":"API_KEY=hunter2 go test ./... -run Secret"}}`, KindStep, "", "Bash · go", false},
		{`{"hook_event_name":"PreToolUse",` + common + `,"tool_name":"Bash","tool_use_id":"c1","tool_input":{"command":["bash","-lc","curl -H 'token: hunter2' https://private.example"]}}`, KindStep, "", "Bash · curl", false},
		{`{"hook_event_name":"PreToolUse",` + common + `,"tool_name":"apply_patch","tool_use_id":"c2","tool_input":{"command":"` + patch + `"}}`, KindStep, "", "Edit · keys.go +1", false},
		{`{"hook_event_name":"PreToolUse",` + common + `,"tool_name":"mcp__github__create_issue","tool_use_id":"c3","tool_input":{"title":"secret"}}`, KindStep, "", "github · create_issue", false},
		{`{"hook_event_name":"PreToolUse",` + common + `,"tool_name":"view_image","tool_use_id":"c4","tool_input":{"path":"/private/secret.png"}}`, KindStep, "", "view_image", false},
		{`{"hook_event_name":"PostToolUse",` + common + `,"tool_name":"Bash","tool_use_id":"c1","tool_input":{"command":"cat secret"},"tool_response":"hunter2"}`, KindStepDone, "", "", false},
		{`{"hook_event_name":"PermissionRequest",` + common + `,"tool_name":"Bash","tool_input":{"command":"rm -rf private","description":"delete the secret folder"}}`, KindHeld, "", "", false},
		{`{"hook_event_name":"Stop",` + common + `,"stop_hook_active":false,"last_assistant_message":"here is the secret"}`, KindRest, "", "", false},
		{`{"hook_event_name":"Interrupt",` + common + `}`, KindStepDone, "interrupt", "", false},
		{`{"hook_event_name":"SessionEnd","session_id":"thr_1","cwd":"/x/shop","transcript_path":null,"reason":"other"}`, KindBye, "other", "", false},
		{`{"hook_event_name":"PreModelRequest",` + common + `}`, "", "", "", true},
		{`{"hook_event_name":"SubagentStop",` + common + `,"last_assistant_message":"secret"}`, "", "", "", true},
		{`{"hook_event_name":"PreToolUse","tool_name":"Bash"}`, "", "", "", true}, // no session id
	}
	for _, c := range cases {
		e, ok := codexEvent(payload(t, c.json), time.Now())
		if ok == c.skip {
			t.Errorf("%s: recorded=%v, want %v", c.json, ok, !c.skip)
			continue
		}
		if c.skip {
			continue
		}
		if e.Kind != c.kind || e.Reason != c.reason || e.Label != c.label || e.Source != "codex" {
			t.Errorf("%s:\n got  kind=%q reason=%q label=%q source=%q\n want kind=%q reason=%q label=%q",
				c.json, e.Kind, e.Reason, e.Label, e.Source, c.kind, c.reason, c.label)
		}
		b, _ := json.Marshal(e)
		for _, secret := range []string{"secret", "hunter2", "private", "API_KEY", "plans", "token", "rm -rf", "rollout", "gpt-x"} {
			if strings.Contains(strings.ToLower(string(b)), strings.ToLower(secret)) {
				t.Errorf("event leaked %q: %s", secret, b)
			}
		}
	}
	e, _ := codexEvent(payload(t, `{"hook_event_name":"SessionStart",`+common+`,"source":"startup"}`), time.Now())
	if e.Name != "shop" {
		t.Errorf("name %q, want the folder", e.Name)
	}
}

// The hook must survive any input without printing or panicking.
func TestCodexHookNeverFails(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, in := range []string{"", "not json", "[]", `{"hook_event_name":42}`, `{"session_id":"s","hook_event_name":"PreToolUse","tool_input":"oops"}`} {
		codexHook(strings.NewReader(in))
	}
	codexHook(strings.NewReader(`{"session_id":"s","hook_event_name":"UserPromptSubmit","cwd":"/x/demo","prompt":"hi"}`))
	b, err := os.ReadFile(eventsPath())
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), "\n"); n != 2 {
		t.Fatalf("want two events recorded, got %d:\n%s", n, b)
	}
}

func TestCodexSetup(t *testing.T) {
	const bin = "/home/me/.trackside/bin/trackside"
	existing := `{
  "description": "my hooks",
  "hooks": {
    "PreToolUse": [{"matcher": "^Bash$", "hooks": [{"type": "command", "command": "my-policy", "timeout": 30}]}],
    "Stop": [{"hooks": [{"type": "command", "command": "'/x/.trackside/bin/trackside' hook claude"}]}]
  }
}`
	out, changed, err := addHooksFor(codexAgent, []byte(existing), bin)
	if err != nil || len(changed) != len(codexEvents) {
		t.Fatalf("changed %v, err %v", changed, err)
	}
	var parsed struct {
		Description string
		Hooks       map[string][]struct {
			Matcher string
			Hooks   []map[string]any
		}
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if parsed.Description != "my hooks" || len(parsed.Hooks["PreToolUse"]) != 2 || parsed.Hooks["PreToolUse"][0].Hooks[0]["command"] != "my-policy" {
		t.Fatalf("lost the user's own hooks:\n%s", out)
	}
	for _, ev := range codexEvents {
		groups := parsed.Hooks[ev]
		h := groups[len(groups)-1].Hooks[0]
		if h["command"] != "'"+bin+"' hook codex" {
			t.Errorf("%s: command %v", ev, h["command"])
		}
		timeout, _ := h["timeout"].(float64)
		switch ev {
		case "SessionEnd": // Codex runs it in place, for at most 3 seconds
			if h["async"] != nil || timeout > 3 {
				t.Errorf("SessionEnd: async=%v timeout=%v", h["async"], timeout)
			}
		case "Interrupt":
			if timeout > 3 {
				t.Errorf("Interrupt timeout %v", timeout)
			}
		default:
			if h["async"] != true {
				t.Errorf("%s should run in the background", ev)
			}
		}
	}

	// Running setup again leaves every entry exactly as it was: Codex trusts
	// hooks by their exact text, so a rewrite would need trusting again.
	again, changed, _ := addHooksFor(codexAgent, out, bin)
	if len(changed) != 0 || string(again) != string(out) {
		t.Fatalf("second setup changed %v", changed)
	}

	// Removing takes out only Trackside's Codex hooks — not the user's, and
	// not a Claude entry that happens to be in the same file.
	back, removed, err := removeHooksFor(codexAgent, out)
	if err != nil || len(removed) != len(codexEvents) {
		t.Fatalf("removed %v, err %v", removed, err)
	}
	s := string(back)
	if strings.Contains(s, "hook codex") || !strings.Contains(s, "my-policy") || !strings.Contains(s, "hook claude") {
		t.Fatalf("remove went wrong:\n%s", s)
	}
}

func TestCodexFiles(t *testing.T) {
	t.Setenv("CODEX_HOME", "")
	if got := codexAgent.userFile("/home/me"); got != "/home/me/.codex/hooks.json" {
		t.Errorf("user file %s", got)
	}
	t.Setenv("CODEX_HOME", "/elsewhere/codex")
	if got := codexAgent.userFile("/home/me"); got != "/elsewhere/codex/hooks.json" {
		t.Errorf("with CODEX_HOME: %s", got)
	}
	dir := t.TempDir()
	toml := filepath.Join(dir, "config.toml")
	os.WriteFile(toml, []byte("model = \"x\"\n[mcp_servers.a]\ncommand = \"hooks\"\n"), 0o600)
	if note := codexTOMLNote(toml); note != "" {
		t.Errorf("no [hooks] table, but got a note: %s", note)
	}
	// Codex records trust under [hooks.state]: that isn't a second set of hooks.
	os.WriteFile(toml, []byte("[hooks.state]\n\n[hooks.state.\"/h/.codex/hooks.json:stop:0:0\"]\ntrusted_hash = \"x\"\n"), 0o600)
	if note := codexTOMLNote(toml); note != "" {
		t.Errorf("trust records aren't hooks, but got a note: %s", note)
	}
	os.WriteFile(toml, []byte("model = \"x\"\n\n[[hooks.PreToolUse]]\nmatcher = \"^Bash$\"\n"), 0o600)
	if note := codexTOMLNote(toml); note == "" {
		t.Error("missed a [[hooks.PreToolUse]] table")
	}
	os.WriteFile(toml, []byte("[hooks]\nStop = []\n"), 0o600)
	if note := codexTOMLNote(toml); note == "" {
		t.Error("missed a [hooks] table")
	}
}
