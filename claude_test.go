package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func payload(t *testing.T, s string) map[string]any {
	t.Helper()
	var p map[string]any
	if err := json.Unmarshal([]byte(s), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestClaudeEvents(t *testing.T) {
	cases := []struct {
		json         string
		kind, reason string
		label        string
		skip         bool
	}{
		{`{"hook_event_name":"SessionStart","session_id":"s","cwd":"/x/proj","source":"startup"}`, KindHello, "startup", "", false},
		{`{"hook_event_name":"UserPromptSubmit","session_id":"s","prompt":"secret plans"}`, KindPrompt, "", "", false},
		{`{"hook_event_name":"PreToolUse","session_id":"s","tool_name":"Bash","tool_input":{"command":"API_KEY=hunter2 go test ./... -run Secret"}}`, KindStep, "", "Bash · go", false},
		{`{"hook_event_name":"PreToolUse","session_id":"s","tool_name":"Edit","tool_input":{"file_path":"/home/me/private/notes.md","old_string":"x"}}`, KindStep, "", "Edit · notes.md", false},
		{`{"hook_event_name":"PreToolUse","session_id":"s","tool_name":"WebFetch","tool_input":{"url":"https://go.dev/doc?q=secret"}}`, KindStep, "", "WebFetch · go.dev", false},
		{`{"hook_event_name":"PreToolUse","session_id":"s","tool_name":"mcp__github__create_issue","tool_input":{}}`, KindStep, "", "github · create_issue", false},
		{`{"hook_event_name":"PostToolUse","session_id":"s","tool_name":"Bash"}`, KindStepDone, "", "", false},
		{`{"hook_event_name":"PostToolUseFailure","session_id":"s","is_interrupt":true}`, KindStepDone, "interrupt", "", false},
		{`{"hook_event_name":"PermissionRequest","session_id":"s","tool_name":"Bash"}`, KindHeld, "", "", false},
		{`{"hook_event_name":"Notification","session_id":"s","notification_type":"permission_prompt"}`, KindHeld, "", "", false},
		{`{"hook_event_name":"Notification","session_id":"s","notification_type":"idle_prompt"}`, KindRest, "", "", false},
		{`{"hook_event_name":"Notification","session_id":"s","notification_type":"auth_success"}`, "", "", "", true},
		{`{"hook_event_name":"Stop","session_id":"s","last_assistant_message":"private reply"}`, KindRest, "", "", false},
		{`{"hook_event_name":"StopFailure","session_id":"s","error":"rate_limit"}`, KindRest, "", "", false},
		{`{"hook_event_name":"SessionEnd","session_id":"s","reason":"clear"}`, KindBye, "clear", "", false},
		{`{"hook_event_name":"SubagentStop","session_id":"s"}`, "", "", "", true},
		{`{"hook_event_name":"PreToolUse","tool_name":"Bash"}`, "", "", "", true}, // no session id
	}
	for _, c := range cases {
		e, ok := claudeEvent(payload(t, c.json), time.Now())
		if ok == c.skip {
			t.Errorf("%s: recorded=%v, want %v", c.json, ok, !c.skip)
			continue
		}
		if c.skip {
			continue
		}
		if e.Kind != c.kind || e.Reason != c.reason || e.Label != c.label {
			t.Errorf("%s:\n got  kind=%q reason=%q label=%q\n want kind=%q reason=%q label=%q",
				c.json, e.Kind, e.Reason, e.Label, c.kind, c.reason, c.label)
		}
		// Nothing private may leave the payload.
		b, _ := json.Marshal(e)
		for _, secret := range []string{"secret", "hunter2", "private", "API_KEY", "plans"} {
			if strings.Contains(strings.ToLower(string(b)), strings.ToLower(secret)) {
				t.Errorf("event leaked %q: %s", secret, b)
			}
		}
	}
}

func TestClaudeNameIsTheFolder(t *testing.T) {
	os.Unsetenv("CLAUDE_PROJECT_DIR")
	e, _ := claudeEvent(payload(t, `{"hook_event_name":"SessionStart","session_id":"s","cwd":"/Users/me/Projects/trackside"}`), time.Now())
	if e.Name != "trackside" {
		t.Fatalf("name %q", e.Name)
	}
	// A session's title is a summary of the conversation: it never names the line.
	e, _ = claudeEvent(payload(t, `{"hook_event_name":"UserPromptSubmit","session_id":"s","cwd":"/x/shop","session_title":"Fix secret login bug"}`), time.Now())
	if e.Name != "shop" {
		t.Fatalf("name %q, want the folder", e.Name)
	}
}

// The hook must survive any input without printing or panicking.
func TestClaudeHookNeverFails(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, in := range []string{"", "not json", "[]", `{"hook_event_name":42}`, `{"session_id":"s","hook_event_name":"PreToolUse","tool_input":"oops"}`} {
		claudeHook(strings.NewReader(in))
	}
	claudeHook(strings.NewReader(`{"session_id":"s","hook_event_name":"UserPromptSubmit","cwd":"/x/demo"}`))
	b, err := os.ReadFile(eventsPath())
	if err != nil {
		t.Fatal(err)
	}
	// The odd tool_input still records a step (with no label); the rest are rejected.
	if n := strings.Count(string(b), "\n"); n != 2 {
		t.Fatalf("want two events recorded, got %d:\n%s", n, b)
	}
	if info, _ := os.Stat(eventsPath()); info.Mode().Perm() != 0o600 {
		t.Fatalf("events file mode %v, want 0600", info.Mode().Perm())
	}
}
