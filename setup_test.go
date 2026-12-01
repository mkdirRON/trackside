package main

import (
	"encoding/json"
	"strings"
	"testing"
)

const existingSettings = `{
  "model": "opus",
  "hooks": {
    "PreToolUse": [
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "my-linter"}]}
    ]
  },
  "permissions": {"allow": ["Bash(go test:*)"]}
}`

func TestSetupKeepsEverythingElse(t *testing.T) {
	out, changed, err := addHooksFor(claudeAgent, []byte(existingSettings), "/home/me/.trackside/bin/trackside")
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != len(claudeEvents) {
		t.Fatalf("changed %v", changed)
	}
	s := string(out)
	// Other settings and hooks survive, in their order.
	for _, want := range []string{`"model": "opus"`, `"my-linter"`, `"Bash(go test:*)"`} {
		if !strings.Contains(s, want) {
			t.Errorf("lost %s", want)
		}
	}
	if strings.Index(s, `"model"`) > strings.Index(s, `"hooks"`) || strings.Index(s, `"hooks"`) > strings.Index(s, `"permissions"`) {
		t.Error("top-level settings changed order")
	}
	var parsed map[string]any
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("result isn't valid JSON: %v\n%s", err, s)
	}
	pre := parsed["hooks"].(map[string]any)["PreToolUse"].([]any)
	if len(pre) != 2 {
		t.Fatalf("PreToolUse should keep the linter and add Trackside, got %d groups", len(pre))
	}
	end := parsed["hooks"].(map[string]any)["SessionEnd"].([]any)[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)
	if end["async"] != nil {
		t.Error("SessionEnd must run in place, not in the background")
	}
	if !strings.Contains(end["command"].(string), "'/home/me/.trackside/bin/trackside' hook claude") {
		t.Errorf("command %v", end["command"])
	}

	// Running setup again changes nothing.
	again, changed, _ := addHooksFor(claudeAgent, out, "/home/me/.trackside/bin/trackside")
	if len(changed) != 0 || string(again) != s {
		t.Fatalf("second setup changed %v", changed)
	}

	// Removing takes out only Trackside's hooks.
	back, removed, err := removeHooksFor(claudeAgent, out)
	if err != nil || len(removed) != len(claudeEvents) {
		t.Fatalf("removed %v, %v", removed, err)
	}
	if strings.Contains(string(back), hookMarker) || !strings.Contains(string(back), "my-linter") {
		t.Fatalf("remove went wrong:\n%s", back)
	}
}

// Removing must only take Trackside's handler out of a group it shares, and
// must leave another tool's "hook claude" alone.
func TestRemoveOnlyOurHandlers(t *testing.T) {
	in := `{"hooks": {"Stop": [
	  {"hooks": [{"type": "command", "command": "notify-me"}, {"type": "command", "command": "'/x/.trackside/bin/trackside' hook claude"}]},
	  {"hooks": [{"type": "command", "command": "othertool hook claude"}]}
	]}}`
	out, changed, err := removeHooksFor(claudeAgent, []byte(in))
	if err != nil || len(changed) != 1 {
		t.Fatalf("changed %v, err %v", changed, err)
	}
	s := string(out)
	if strings.Contains(s, "trackside") || !strings.Contains(s, "notify-me") || !strings.Contains(s, "othertool hook claude") {
		t.Fatalf("wrong result:\n%s", s)
	}
}

func TestSetupOnEmptyAndMissingSettings(t *testing.T) {
	for _, in := range []string{"", "{}", "  \n"} {
		out, changed, err := addHooksFor(claudeAgent, []byte(in), "/bin/trackside")
		if err != nil || len(changed) != len(claudeEvents) {
			t.Fatalf("%q: %v %v", in, changed, err)
		}
		var parsed map[string]any
		if err := json.Unmarshal(out, &parsed); err != nil {
			t.Fatalf("%q: invalid JSON %v", in, err)
		}
		back, _, _ := removeHooksFor(claudeAgent, out)
		if strings.Contains(string(back), "hooks") {
			t.Fatalf("%q: removing should drop the empty hooks setting:\n%s", in, back)
		}
	}
	if _, _, err := addHooksFor(claudeAgent, []byte("[1,2]"), "/bin/trackside"); err == nil {
		t.Fatal("a settings file that isn't an object should be refused, not overwritten")
	}
}
