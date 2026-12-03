package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestHelperAgent is not a test: run again by the crew tests (with
// TRACKSIDE_FAKE_AGENT set), it plays an agent, so they spend nothing.
func TestHelperAgent(t *testing.T) {
	mode := os.Getenv("TRACKSIDE_FAKE_AGENT")
	if mode == "" {
		return
	}
	in := bufio.NewScanner(os.Stdin)
	say := func(v any) { b, _ := json.Marshal(v); fmt.Println(string(b)) }
	commit := func() { // its work, committed on its branch
		os.WriteFile("crew-work.txt", []byte("done\n"), 0o644)
		exec.Command("git", "add", "crew-work.txt").Run()
		exec.Command("git", "commit", "-qm", "Crew work").Run()
	}
	switch mode {
	case "claude": // Claude Code in stream-json: two permission prompts, then the result
		in.Scan() // the task
		say(map[string]any{"type": "system", "subtype": "init", "session_id": "fake-session"})
		say(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
			map[string]any{"type": "tool_use", "name": "Bash", "input": map[string]any{"command": "go test ./secret/..."}}}}})
		say(map[string]any{"type": "control_request", "request_id": "r1", "request": map[string]any{
			"subtype": "can_use_tool", "tool_name": "Bash", "input": map[string]any{"command": "go test ./secret/..."}}})
		say(map[string]any{"type": "control_request", "request_id": "r2", "request": map[string]any{
			"subtype": "can_use_tool", "tool_name": "Write", "input": map[string]any{"file_path": "/outside/private.txt", "content": "x"}}})
		var got []string
		for len(got) < 2 && in.Scan() {
			var r struct {
				Response struct {
					RequestID string `json:"request_id"`
					Response  struct {
						Behavior string `json:"behavior"`
					} `json:"response"`
				} `json:"response"`
			}
			json.Unmarshal(in.Bytes(), &r)
			got = append(got, r.Response.RequestID+"="+r.Response.Response.Behavior)
		}
		commit()
		say(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": "answers: " + strings.Join(got, ",")})
		for in.Scan() { // until stdin closes
		}
	case "acp": // an ACP agent: a tool call, a permission request, a message, the end of the turn
		var prompt json.RawMessage
		for in.Scan() {
			var m struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Result json.RawMessage `json:"result"`
			}
			json.Unmarshal(in.Bytes(), &m)
			switch m.Method {
			case "initialize":
				say(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"protocolVersion": 1}})
			case "session/new":
				say(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"sessionId": "s1"}})
			case "session/prompt":
				prompt = m.ID
				say(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "s1",
					"update": map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t1", "title": "Run go test ./secret/...",
						"kind": "execute", "status": "pending", "locations": []any{map[string]any{"path": "/repo/pkg/main_test.go"}}}}})
				say(map[string]any{"jsonrpc": "2.0", "id": 99, "method": "session/request_permission", "params": map[string]any{
					"sessionId": "s1", "toolCall": map[string]any{"toolCallId": "t1", "title": "Run go test ./secret/...", "kind": "execute"},
					"options": []any{map[string]any{"optionId": "yes-once", "name": "Allow", "kind": "allow_once"},
						map[string]any{"optionId": "no-once", "name": "Reject", "kind": "reject_once"}}}})
			case "":
				var r struct {
					Outcome struct {
						OptionID string `json:"optionId"`
					} `json:"outcome"`
				}
				json.Unmarshal(m.Result, &r)
				commit()
				say(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "s1",
					"update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "chose " + r.Outcome.OptionID}}}})
				say(map[string]any{"jsonrpc": "2.0", "id": prompt, "result": map[string]any{"stopReason": "end_turn"}})
			}
		}
	case "exit": // dies at once, like a wrong command
		os.Exit(3)
	case "acp-quick": // answers the prompt and leaves straight away
		for in.Scan() {
			var m struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			json.Unmarshal(in.Bytes(), &m)
			switch m.Method {
			case "initialize":
				say(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"protocolVersion": 1}})
			case "session/new":
				say(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"sessionId": "s1"}})
			case "session/prompt":
				say(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"stopReason": "end_turn"}})
				os.Exit(0)
			}
		}
	case "hang": // starts a child, then works forever: stopping must end both
		child := exec.Command("sleep", "60")
		child.Start()
		os.WriteFile(os.Getenv("TRACKSIDE_FAKE_PIDFILE"), []byte(strconv.Itoa(child.Process.Pid)), 0o644)
		in.Scan()
		time.Sleep(time.Hour)
	}
	os.Exit(0)
}

// helperArgv runs this test binary as the fake agent.
func helperArgv() []string { return []string{os.Args[0], "-test.run=^TestHelperAgent$", "--"} }

// crewSetup is a temporary home and a git repo with one commit, and an App
// with the crew's channels.
func crewSetup(t *testing.T) (*App, string) {
	t.Helper()
	isolateHome(t)
	t.Setenv("PATH", "/usr/bin:/bin") // git
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "Test")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "test@example.com")
	}
	repo := filepath.Join(t.TempDir(), "proj")
	os.MkdirAll(repo, 0o755)
	for _, args := range [][]string{{"init", "-q"}, {"commit", "-q", "--allow-empty", "-m", "start"}} {
		if out, err := gitCmd(repo, args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	a := newTestApp()
	a.crewEvents = make(chan crewEvent, 64)
	return a, repo
}

// pump runs crew updates through the app, as the main loop does, until
// done says so.
func pump(t *testing.T, a *App, done func() bool) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for !done() {
		select {
		case ev := <-a.crewEvents:
			a.crewHeard(ev)
		case <-deadline:
			t.Fatalf("timed out; crew %+v, asks %d", a.crew[0], len(a.asks))
		}
	}
}

// A Claude crew member: the start card first, then its worktree, its
// permission prompts in order, your answers back to it, its result and
// commits, and its line on the map with labels only.
func TestCrewWithClaude(t *testing.T) {
	a, repo := crewSetup(t)
	t.Setenv("TRACKSIDE_FAKE_AGENT", "claude")
	claudeArgv = helperArgv()
	defer func() { claudeArgv = []string{"claude"} }()

	if _, err := a.crewRequest("start_crew", map[string]string{"folder": repo, "name": "tests", "task": "run the tests"}); err != nil {
		t.Fatal(err)
	}
	if len(a.asks) != 1 || !a.asks[0].start || !strings.Contains(strings.Join(a.asks[0].lines, "\n"), "task: run the tests") {
		t.Fatalf("the start card: %+v", a.asks)
	}
	if _, err := a.crewRequest("start_crew", map[string]string{"folder": repo, "name": "more", "task": "x"}); err == nil {
		t.Error("a second crew member at once should be refused")
	}
	m := a.crew[0]
	if _, err := os.Stat(m.worktree); err == nil {
		t.Fatal("nothing should exist before you say yes")
	}
	a.answer(true)
	if _, err := os.Stat(m.worktree); err != nil || m.state != crewWorking {
		t.Fatalf("after yes: %v, state %s (%s)", err, m.state, m.result)
	}

	pump(t, a, func() bool { return len(a.asks) == 2 })
	if !strings.Contains(a.asks[0].title, "go test ./secret/...") || !strings.Contains(a.asks[1].title, "/outside/private.txt") {
		t.Fatalf("the approval cards, in order: %q / %q", a.asks[0].title, a.asks[1].title)
	}
	for _, q := range a.asks { // both have been waiting a while: the second behind the first
		q.at = time.Now().Add(-2 * answerGrace)
	}
	a.handleKey("y") // allow the command
	if m.state != crewWaiting {
		t.Errorf("with a second question waiting, it's %q, not waiting", m.state)
	}
	a.handleKey("y") // a double-press: the write was only now shown
	if len(a.asks) != 1 {
		t.Fatal("a second y straight away answered a question that was only just shown")
	}
	a.asks[0].at = time.Now().Add(-2 * answerGrace)
	a.handleKey("n") // deny the write
	pump(t, a, func() bool { return m.state == crewFinished })
	if m.result != "answers: r1=allow,r2=deny" {
		t.Errorf("what it was told: %q", m.result)
	}
	res, _ := a.crewRequest("crew_result", map[string]string{"name": "crew·tests"})
	if !strings.Contains(res, "Crew work") || !strings.Contains(res, "trackside/tests") {
		t.Errorf("its result should show its commit and branch: %q", res)
	}
	pump(t, a, func() bool { return !m.running() })

	events, _ := os.ReadFile(eventsPath())
	if !strings.Contains(string(events), `"name":"crew·tests"`) || !strings.Contains(string(events), "Bash · go") {
		t.Errorf("its line on the map: %s", events)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(events)), "\n") {
		if strings.Contains(line, `"src":"crew"`) && !strings.Contains(line, `"pid":`) {
			t.Errorf("a crew event without its process id, so the map can't tell if it's gone: %s", line)
		}
	}
	if strings.Contains(string(events), "secret") || strings.Contains(string(events), "private.txt") {
		t.Errorf("a command or file path leaked into the events file: %s", events)
	}
}

// An ACP crew member, from the agents file: its tool call becomes a step,
// its permission request a card, and your answer the option it picks.
func TestCrewWithACP(t *testing.T) {
	a, repo := crewSetup(t)
	t.Setenv("TRACKSIDE_FAKE_AGENT", "acp")
	agents, _ := json.Marshal(map[string]any{"agents": map[string]any{"fake": helperArgv()}})
	os.MkdirAll(dataDir(), 0o700)
	os.WriteFile(filepath.Join(dataDir(), "agents.json"), agents, 0o600)

	out, _ := a.crewRequest("crew", nil)
	if !strings.Contains(out, "claude, fake") {
		t.Fatalf("the crew tool should list the agents: %q", out)
	}
	if _, err := a.crewRequest("start_crew", map[string]string{"agent": "fake", "folder": repo, "name": "acp", "task": "run the tests"}); err != nil {
		t.Fatal(err)
	}
	a.answer(true)
	m := a.crew[0]
	pump(t, a, func() bool { return len(a.asks) == 1 })
	if !strings.Contains(a.asks[0].title, "Run") || !strings.Contains(a.asks[0].title, "go test ./secret/...") {
		t.Errorf("the approval card: %q", a.asks[0].title)
	}
	a.answer(true)
	pump(t, a, func() bool { return m.state == crewFinished })
	if m.result != "chose yes-once" {
		t.Errorf("its last message: %q", m.result)
	}
	pump(t, a, func() bool { return !m.running() })
	events, _ := os.ReadFile(eventsPath())
	if !strings.Contains(string(events), "Run · main_test.go") || strings.Contains(string(events), "secret") {
		t.Errorf("its steps should be labels only: %s", events)
	}
}

// Stopping a crew member ends everything it started; its worktree and
// branch stay.
func TestCrewStopEndsItsProcesses(t *testing.T) {
	a, repo := crewSetup(t)
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	t.Setenv("TRACKSIDE_FAKE_AGENT", "hang")
	t.Setenv("TRACKSIDE_FAKE_PIDFILE", pidFile)
	claudeArgv = helperArgv()
	defer func() { claudeArgv = []string{"claude"} }()
	a.crewRequest("start_crew", map[string]string{"folder": repo, "name": "stuck", "task": "never finish"})
	a.answer(true)
	var child int
	for i := 0; i < 100 && child == 0; i++ {
		b, _ := os.ReadFile(pidFile)
		child, _ = strconv.Atoi(string(b))
		time.Sleep(50 * time.Millisecond)
	}
	if child == 0 {
		t.Fatal("the fake agent didn't start its child")
	}
	if out, _ := a.crewRequest("stop_crew", map[string]string{"name": "stuck"}); !strings.Contains(out, "kept") {
		t.Errorf("stop: %q", out)
	}
	for i := 0; i < 80 && syscall.Kill(child, 0) == nil; i++ {
		time.Sleep(50 * time.Millisecond)
	}
	if syscall.Kill(child, 0) == nil {
		syscall.Kill(child, syscall.SIGKILL)
		t.Error("a process the crew member started outlived it")
	}
	if _, err := os.Stat(a.crew[0].worktree); err != nil {
		t.Error("stopping shouldn't remove its worktree")
	}
}

// A start request is checked before you're asked: a full path to a git
// repo, a short name, a task, and a branch and worktree that don't exist.
func TestPlanCrewChecks(t *testing.T) {
	_, repo := crewSetup(t)
	plain := t.TempDir()
	for _, c := range []struct{ folder, name, task, want string }{
		{"proj", "x", "t", "full path"},
		{plain, "x", "t", "git repo"},
		{repo, "Bad Name!", "t", "lowercase"},
		{repo, "x", " ", "empty"},
	} {
		if _, err := planCrew("claude", c.folder, c.name, c.task); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v", c, err)
		}
	}
	gitCmd(repo, "branch", "trackside/taken").Run()
	if _, err := planCrew("claude", repo, "taken", "t"); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("an existing branch: %v", err)
	}
}

// The brain's crew tools reach this window's app through its socket.
func TestCrewSocket(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "ts") // a socket's path must be short
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("HOME", home)
	a := newTestApp()
	a.crewReqs = make(chan crewReq)
	if err := a.listenCrew(); err != nil {
		t.Fatal(err)
	}
	defer a.closeCrew()
	if fi, err := os.Stat(a.sock); err != nil || fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("the socket should be yours only: %v %v", fi.Mode(), err)
	}
	go func() { a.handleCrewReq(<-a.crewReqs) }() // the main loop
	t.Setenv("TRACKSIDE_SOCKET", a.sock)
	out, err := callCrew("crew", nil)
	if err != nil || !strings.Contains(out, "No crew members yet") {
		t.Errorf("through the socket: %q, %v", out, err)
	}
}

// A waiting question shows on every screen: in the drawer when it's open,
// otherwise in a bar along the top. y and n answer it anywhere, typing
// waits, and c opens the drawer to show the whole card.
func TestAsksOnScreen(t *testing.T) {
	a, repo := crewSetup(t)
	a.cols, a.rows, a.mapRows = 100, 30, 26
	th := themes["cyber"]
	a.crewRequest("start_crew", map[string]string{"folder": repo, "name": "docs",
		"task": strings.Repeat("Rewrite the README so a newcomer can follow it. ", 6)})

	a.screen = screenMenu
	bar := a.askBar(th)
	if len(bar) != 1 || bar[0].row != 1 || utf8RuneCount(bar[0].plain) != a.cols || !strings.Contains(bar[0].plain, "Start crew·docs") {
		t.Fatalf("the bar on the menu: %+v", bar)
	}
	if _, relayout := a.handleKey("c"); !relayout || a.screen != screenMap || a.sc != a.live || !a.chat.open {
		t.Fatalf("c should open the drawer on the live map: screen %s, open %v", a.screen, a.chat.open)
	}
	if a.askBar(th) != nil {
		t.Error("with the drawer open, the card is there, not in a bar")
	}
	rows := a.chatRows(th)
	text := ""
	for _, l := range rows {
		if utf8RuneCount(l.plain) != l.width {
			t.Errorf("a drawer row doesn't fit: %q", l.plain)
		}
		text += l.plain
	}
	if len(rows) != a.mapRows || !strings.Contains(text, "y start · n no") || !strings.Contains(text, "worktree:") {
		t.Errorf("the start card in the drawer:\n%s", text)
	}
	a.handleKey("x")
	if len(a.chat.input) != 0 {
		t.Error("typing should wait while a question is open")
	}
	a.handleKey("y") // pressed as it appeared: for something else
	if len(a.asks) != 1 {
		t.Fatal("a y in a question's first second shouldn't answer it")
	}
	a.asks[0].at = time.Now().Add(-2 * answerGrace)
	a.handleKey("n")
	if len(a.asks) != 0 || a.crew[0].state != crewDeclined {
		t.Errorf("n: %d asks, state %s", len(a.asks), a.crew[0].state)
	}
}

func utf8RuneCount(s string) int { return len([]rune(s)) }

// ACP agents that end early don't take Trackside down: one that dies at
// once (a wrong command, say), and one that answers and leaves at once.
func TestCrewACPAgentsThatEndEarly(t *testing.T) {
	for _, mode := range []string{"exit", "acp-quick"} {
		a, repo := crewSetup(t)
		t.Setenv("TRACKSIDE_FAKE_AGENT", mode)
		agents, _ := json.Marshal(map[string]any{"agents": map[string]any{"fake": helperArgv()}})
		os.MkdirAll(dataDir(), 0o700)
		os.WriteFile(filepath.Join(dataDir(), "agents.json"), agents, 0o600)
		a.crewRequest("start_crew", map[string]string{"agent": "fake", "folder": repo, "name": "early", "task": "t"})
		a.answer(true)
		m := a.crew[0]
		pump(t, a, func() bool { return !m.running() })
		if mode == "exit" && m.state != crewFailed {
			t.Errorf("%s: state %s (%s)", mode, m.state, m.result)
		}
		if mode == "acp-quick" && m.state != crewFinished {
			t.Errorf("%s: state %s (%s)", mode, m.state, m.result)
		}
	}
}

// An agent that isn't installed is caught before anything is made.
func TestCrewMissingAgent(t *testing.T) {
	a, repo := crewSetup(t)
	agents, _ := json.Marshal(map[string]any{"agents": map[string]any{"gone": []string{"/no/such/agent"}}})
	os.MkdirAll(dataDir(), 0o700)
	os.WriteFile(filepath.Join(dataDir(), "agents.json"), agents, 0o600)
	a.crewRequest("start_crew", map[string]string{"agent": "gone", "folder": repo, "name": "gone", "task": "t"})
	a.answer(true)
	m := a.crew[0]
	if m.state != crewFailed || !strings.Contains(m.result, "isn't installed") {
		t.Errorf("state %s: %s", m.state, m.result)
	}
	if _, err := os.Stat(m.worktree); err == nil {
		t.Error("no worktree should be made for an agent that can't run")
	}
}

// Quitting stops a working crew member and takes its line off the map.
func TestCrewQuit(t *testing.T) {
	a, repo := crewSetup(t)
	t.Setenv("TRACKSIDE_FAKE_AGENT", "hang")
	t.Setenv("TRACKSIDE_FAKE_PIDFILE", filepath.Join(t.TempDir(), "pid"))
	claudeArgv = helperArgv()
	defer func() { claudeArgv = []string{"claude"} }()
	a.crewRequest("start_crew", map[string]string{"folder": repo, "name": "late", "task": "t"})
	a.answer(true)
	a.stopCrew()
	events, _ := os.ReadFile(eventsPath())
	if a.crew[0].state != crewStopped || !strings.Contains(string(events), `"kind":"bye"`) {
		t.Errorf("state %s; events %s", a.crew[0].state, events)
	}
}
