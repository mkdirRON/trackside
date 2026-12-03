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
	"sync"
	"syscall"
	"time"
)

// How Trackside drives the agents the Conductor starts (its crew). Each kind
// of agent is a Backend; the crew code only sees a Session. Two backends:
//
//   - claude: Claude Code itself (claude -p, stream-json), which runs on your
//     Claude plan.
//   - acp: any agent that speaks the Agent Client Protocol (JSON-RPC over
//     stdio; agentclientprotocol.com): Gemini CLI, Goose, OpenCode, Cursor,
//     Copilot, and Claude or Codex through their ACP adapters. Which ones you
//     have is up to you: ~/.trackside/agents.json names each and its command.
//
// Privacy: a Session reduces what its agent does to labels (a tool and at
// most a file's base name) before anything leaves it. Full commands only
// travel inside an Ask, to be shown on the approval card.

// Session is one crew member's agent at work on its task.
type Session interface {
	Updates() <-chan Update      // closed after the Exited update
	Answer(ask string, yes bool) // your answer to an Ask
	Stop()                       // ends it and everything it started
	PID() int                    // its process, so the live map can tell if it's gone
}

// Update is one thing a session did.
type Update struct {
	Step   string  // started a step: its label, such as "Edit · main.go"
	Ask    *Ask    // asks permission
	Done   *string // finished its task, with its last message
	Failed bool    // ...and it went wrong
	Exited bool    // the process ended
}

// Ask is a permission request.
type Ask struct {
	ID   string
	Tool string // "Bash", "execute", ...
	What string // the command or file: for the approval card only
}

// Backend starts an agent on a task in dir. rules says how a crew member
// works (its own worktree, commit, never push).
type Backend func(dir, task, rules string) (Session, error)

// agentKind is one agent the Conductor can start.
type agentKind struct {
	start   Backend
	command string // the program it runs: checked before anything is made
	desc    string // for the start card
	unasked string // what it may do without asking you
}

// agents are the agents the Conductor can start, by name: claude, plus
// every agent in ~/.trackside/agents.json.
func agents() map[string]agentKind {
	out := map[string]agentKind{"claude": {startClaude, claudeArgv[0], "claude -p (Claude Code, with your login)",
		"It may change files in its worktree and run read-only commands without asking; anything else asks you."}}
	var file struct {
		Agents map[string][]string `json:"agents"`
	}
	if b, err := os.ReadFile(filepath.Join(dataDir(), "agents.json")); err == nil && json.Unmarshal(b, &file) == nil {
		for name, argv := range file.Agents {
			if len(argv) == 0 {
				continue
			}
			argv := argv
			out[name] = agentKind{func(dir, task, rules string) (Session, error) { return startACP(argv, dir, task, rules) },
				argv[0], strings.Join(argv, " ") + " (ACP)",
				"What it does without asking is up to " + name + "; whenever it asks permission, you answer."}
		}
	}
	return out
}

// startProcess starts argv in dir in a process group of its own, so Stop
// can end everything it starts.
func startProcess(argv []string, dir string) (*exec.Cmd, io.WriteCloser, io.ReadCloser, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if log, err := os.OpenFile(filepath.Join(dataDir(), "crew.log"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600); err == nil {
		cmd.Stderr = log
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, nil, err
	}
	return cmd, in, out, nil
}

// stopGroup ends a process and everything it started: politely, then,
// after a second, not. It waits, so quitting can't skip the second part.
func stopGroup(cmd *exec.Cmd, in io.Closer) {
	in.Close()
	pg := cmd.Process.Pid
	syscall.Kill(-pg, syscall.SIGTERM)
	for i := 0; i < 20 && syscall.Kill(-pg, 0) == nil; i++ {
		time.Sleep(50 * time.Millisecond)
	}
	syscall.Kill(-pg, syscall.SIGKILL)
}

// lines reads a process's output a line at a time, until it ends.
func lines(r io.Reader, each func([]byte)) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		each(sc.Bytes())
	}
}

// --- claude: Claude Code over stream-json.

// claudeArgv is the command for a Claude crew member (tests swap in a
// stand-in, so they spend nothing).
var claudeArgv = []string{"claude"}

type claudeSession struct {
	cmd     *exec.Cmd
	in      io.WriteCloser
	updates chan Update
	mu      sync.Mutex
	inputs  map[string]json.RawMessage // what each Ask wants to run, sent back unchanged when allowed
	once    sync.Once
}

// startClaude runs Claude Code on the task. In acceptEdits mode it edits,
// creates and deletes files in its folder without asking; anything else
// comes to us as a permission prompt. It loads only local settings, which a
// fresh worktree doesn't have: not yours (so your hooks and plugins don't
// run for it; its line on the map comes from what it tells us), and not the
// repo's committed ones, whose allow rules could let more through unasked.
func startClaude(dir, task, rules string) (Session, error) {
	argv := append(append([]string{}, claudeArgv...), "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--permission-prompt-tool", "stdio", "--permission-mode", "acceptEdits", "--setting-sources", "local",
		"--no-session-persistence", "--append-system-prompt", rules)
	cmd, in, out, err := startProcess(argv, dir)
	if err != nil {
		return nil, err
	}
	s := &claudeSession{cmd: cmd, in: in, updates: make(chan Update, 64), inputs: map[string]json.RawMessage{}}
	s.send(map[string]any{"type": "user", "message": map[string]any{"role": "user",
		"content": []map[string]any{{"type": "text", "text": task}}}})
	go func() {
		lines(out, s.read)
		cmd.Wait()
		s.updates <- Update{Exited: true}
		close(s.updates)
	}()
	return s, nil
}

func (s *claudeSession) send(v any) {
	b, _ := json.Marshal(v)
	s.in.Write(append(b, '\n'))
}

func (s *claudeSession) read(b []byte) {
	var m struct {
		Type      string `json:"type"`
		RequestID string `json:"request_id"`
		Request   struct {
			Subtype  string          `json:"subtype"`
			ToolName string          `json:"tool_name"`
			Input    json.RawMessage `json:"input"`
		} `json:"request"`
		Message struct {
			Content []struct {
				Type  string         `json:"type"`
				Name  string         `json:"name"`
				Input map[string]any `json:"input"`
			} `json:"content"`
		} `json:"message"`
		IsError bool   `json:"is_error"`
		Result  string `json:"result"`
		Subtype string `json:"subtype"`
	}
	if json.Unmarshal(b, &m) != nil {
		return
	}
	switch {
	case m.Type == "assistant":
		for _, c := range m.Message.Content {
			if c.Type == "tool_use" {
				s.updates <- Update{Step: toolLabel(c.Name, c.Input)}
			}
		}
	case m.Type == "control_request" && m.Request.Subtype == "can_use_tool":
		s.mu.Lock()
		s.inputs[m.RequestID] = m.Request.Input
		s.mu.Unlock()
		s.updates <- Update{Ask: &Ask{ID: m.RequestID, Tool: m.Request.ToolName, What: inputSummary(m.Request.Input)}}
	case m.Type == "result":
		r := m.Result
		if r == "" {
			r = m.Subtype
		}
		s.updates <- Update{Done: &r, Failed: m.IsError}
		s.once.Do(func() { s.in.Close() }) // its task is done: let it exit
	}
}

func (s *claudeSession) Updates() <-chan Update { return s.updates }

func (s *claudeSession) Answer(id string, yes bool) {
	s.mu.Lock()
	input := s.inputs[id]
	delete(s.inputs, id)
	s.mu.Unlock()
	resp := map[string]any{"behavior": "deny", "message": "The person watching Trackside said no."}
	if yes {
		resp = map[string]any{"behavior": "allow", "updatedInput": input}
	}
	s.send(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": id, "response": resp}})
}

func (s *claudeSession) Stop()    { stopGroup(s.cmd, s.in) }
func (s *claudeSession) PID() int { return s.cmd.Process.Pid }

// inputSummary is what a tool call wants, for the approval card: the
// command, or the file, or its input in brief.
func inputSummary(input json.RawMessage) string {
	var in map[string]any
	json.Unmarshal(input, &in)
	for _, k := range []string{"command", "file_path", "url", "pattern"} {
		if v, ok := in[k].(string); ok {
			return v
		}
	}
	return clip(string(input), 120)
}

// --- acp: any Agent Client Protocol agent, over JSON-RPC on stdio.

type acpSession struct {
	cmd     *exec.Cmd
	in      io.WriteCloser
	updates chan Update
	mu      sync.Mutex
	nextID  int
	replies map[int]chan acpMsg      // our requests waiting for answers
	asks    map[string]acpPermission // the agent's permission requests, by our ask id
	msg     strings.Builder          // its message so far
	seen    map[string]bool          // tool calls already reported
}

type acpMsg struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type acpPermission struct {
	id            json.RawMessage // the JSON-RPC id to answer
	allow, reject string          // the option ids for allowing and rejecting it once
}

// startACP starts an ACP agent and gives it the task: initialize, then a
// session in dir, then the prompt. ACP has no system prompt, so the crew
// rules go first in the prompt.
func startACP(argv []string, dir, task, rules string) (Session, error) {
	cmd, in, out, err := startProcess(argv, dir)
	if err != nil {
		return nil, err
	}
	s := &acpSession{cmd: cmd, in: in, updates: make(chan Update, 64), replies: map[int]chan acpMsg{},
		asks: map[string]acpPermission{}, seen: map[string]bool{}}
	ended := make(chan struct{})
	go func() { // reads the agent until it ends
		lines(out, s.read)
		cmd.Wait()
		s.mu.Lock()
		for _, ch := range s.replies { // nobody will answer these now
			close(ch)
		}
		s.replies = map[int]chan acpMsg{}
		s.mu.Unlock()
		close(ended)
	}()
	go func() { // runs the task, and is the one that closes updates
		defer func() {
			<-ended
			s.updates <- Update{Exited: true}
			close(s.updates)
		}()
		fail := func(why string) {
			r := why
			s.updates <- Update{Done: &r, Failed: true}
			s.Stop()
		}
		if _, err := s.call("initialize", map[string]any{"protocolVersion": 1,
			"clientCapabilities": map[string]any{"fs": map[string]any{"readTextFile": false, "writeTextFile": false}, "terminal": false},
			"clientInfo":         map[string]any{"name": "trackside", "version": "1"}}); err != nil {
			fail("it didn't start: " + err.Error())
			return
		}
		res, err := s.call("session/new", map[string]any{"cwd": dir, "mcpServers": []any{}})
		var sess struct {
			SessionID string `json:"sessionId"`
		}
		if err == nil {
			err = json.Unmarshal(res, &sess)
		}
		if err != nil || sess.SessionID == "" {
			fail(fmt.Sprintf("it couldn't open a session (it may need signing in): %v", err))
			return
		}
		res, err = s.call("session/prompt", map[string]any{"sessionId": sess.SessionID,
			"prompt": []map[string]any{{"type": "text", "text": rules + "\n\nYour task:\n" + task}}})
		var turn struct {
			StopReason string `json:"stopReason"`
		}
		json.Unmarshal(res, &turn)
		s.mu.Lock()
		last := strings.TrimSpace(s.msg.String())
		s.mu.Unlock()
		if err != nil {
			fail(err.Error())
			return
		}
		failed := turn.StopReason != "end_turn"
		if failed && last == "" {
			last = "it stopped: " + turn.StopReason
		}
		s.updates <- Update{Done: &last, Failed: failed}
		s.Stop() // one task each: done
	}()
	return s, nil
}

func (s *acpSession) write(v any) {
	b, _ := json.Marshal(v)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.in.Write(append(b, '\n'))
}

// call sends a request and waits for its answer.
func (s *acpSession) call(method string, params any) (json.RawMessage, error) {
	s.mu.Lock()
	s.nextID++
	id, ch := s.nextID, make(chan acpMsg, 1)
	s.replies[id] = ch
	s.mu.Unlock()
	s.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	m, ok := <-ch
	switch {
	case !ok:
		return nil, fmt.Errorf("the agent ended before answering %s", method)
	case m.Error != nil:
		return nil, fmt.Errorf("%s: %s", method, m.Error.Message)
	}
	return m.Result, nil
}

func (s *acpSession) read(b []byte) {
	var m acpMsg
	if json.Unmarshal(b, &m) != nil {
		return
	}
	switch {
	case m.Method == "": // an answer to one of our requests
		var id int
		if json.Unmarshal(m.ID, &id) == nil {
			s.mu.Lock()
			ch := s.replies[id]
			delete(s.replies, id)
			s.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		}
	case m.Method == "session/update":
		var p struct {
			Update struct {
				Kind      string                `json:"sessionUpdate"`
				Content   struct{ Text string } `json:"content"`
				ToolCall  string                `json:"toolCallId"`
				ToolKind  string                `json:"kind"`
				Locations []struct {
					Path string `json:"path"`
				} `json:"locations"`
			} `json:"update"`
		}
		json.Unmarshal(m.Params, &p)
		u := p.Update
		switch u.Kind {
		case "agent_message_chunk":
			s.mu.Lock()
			s.msg.WriteString(u.Content.Text)
			s.mu.Unlock()
		case "tool_call":
			if !s.seen[u.ToolCall] {
				s.seen[u.ToolCall] = true
				label := acpLabel(u.ToolKind)
				if len(u.Locations) > 0 {
					label = clip(label+" · "+filepath.Base(u.Locations[0].Path), 24)
				}
				s.updates <- Update{Step: label}
			}
		}
	case m.Method == "session/request_permission":
		var p struct {
			ToolCall struct {
				Title    string          `json:"title"`
				Kind     string          `json:"kind"`
				RawInput json.RawMessage `json:"rawInput"`
			} `json:"toolCall"`
			Options []struct {
				ID   string `json:"optionId"`
				Kind string `json:"kind"`
			} `json:"options"`
		}
		json.Unmarshal(m.Params, &p)
		perm := acpPermission{id: m.ID}
		for _, o := range p.Options {
			switch {
			case o.Kind == "allow_once" || (o.Kind == "allow_always" && perm.allow == ""):
				perm.allow = o.ID
			case o.Kind == "reject_once" || (o.Kind == "reject_always" && perm.reject == ""):
				perm.reject = o.ID
			}
		}
		what := p.ToolCall.Title
		if len(p.ToolCall.RawInput) > 0 {
			if sum := inputSummary(p.ToolCall.RawInput); sum != "" && sum != "{}" {
				what = sum
			}
		}
		key := string(m.ID)
		s.mu.Lock()
		s.asks[key] = perm
		s.mu.Unlock()
		s.updates <- Update{Ask: &Ask{ID: key, Tool: acpLabel(p.ToolCall.Kind), What: what}}
	default: // something we said we can't do (files, terminals): say so
		if len(m.ID) > 0 {
			s.write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32601, "message": "not supported by Trackside"}})
		}
	}
}

// acpLabel names an ACP tool kind like a step on the map.
func acpLabel(kind string) string {
	switch kind {
	case "":
		return "Step"
	case "execute":
		return "Run"
	}
	return strings.ToUpper(kind[:1]) + kind[1:]
}

func (s *acpSession) Updates() <-chan Update { return s.updates }

func (s *acpSession) Answer(id string, yes bool) {
	s.mu.Lock()
	perm, ok := s.asks[id]
	delete(s.asks, id)
	s.mu.Unlock()
	if !ok {
		return
	}
	option := perm.reject
	if yes {
		option = perm.allow
	}
	outcome := map[string]any{"outcome": "selected", "optionId": option}
	if option == "" { // no such option: the nearest thing to no
		outcome = map[string]any{"outcome": "cancelled"}
	}
	s.write(map[string]any{"jsonrpc": "2.0", "id": perm.id, "result": map[string]any{"outcome": outcome}})
}

func (s *acpSession) Stop()    { stopGroup(s.cmd, s.in) }
func (s *acpSession) PID() int { return s.cmd.Process.Pid }
