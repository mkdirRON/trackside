package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// The Conductor's crew: agents it starts, each in its own git worktree (a
// separate copy of the repo, on a branch of its own), so a crew member never
// edits your checkout. One at a time. Each is driven through a Session (see
// backends.go): Claude Code itself, or any agent that speaks ACP. You say
// yes before one starts, and answer its permission prompts with y or n.
// Its line on the map comes from what its Session reports: labels only.

const maxCrew = 1

// Crew states.
const (
	crewAsking   = "waiting for your OK to start"
	crewDeclined = "not started: you said no"
	crewWorking  = "working"
	crewWaiting  = "waiting for your approval"
	crewFinished = "finished"
	crewFailed   = "failed"
	crewStopped  = "stopped"
)

type crewMember struct {
	name, task, agent string
	repo              string // the repo's top folder
	worktree          string // its own copy of the repo
	branch            string
	base              string // the commit it started from
	state             string
	result            string // its last message, or why it failed
	sess              Session
}

func (m *crewMember) running() bool {
	return m.state == crewAsking || m.state == crewWorking || m.state == crewWaiting
}

// crewEvent is one Session update, labelled with whose it is.
type crewEvent struct {
	name string
	u    Update
}

// ask is a question waiting for your y or n: start a crew member, or let
// one do something it asked permission for.
type ask struct {
	at    time.Time // when it appeared: answers come only after answerGrace
	crew  string
	start bool     // starting it (else a permission prompt)
	id    string   // the permission prompt's id
	title string   // one line, for the bar along the top
	lines []string // the full card, for the drawer
}

// answerGrace is how long a new question ignores y and n: a key you were
// already pressing for something else mustn't answer it.
const answerGrace = time.Second

var crewName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,19}$`)

// git runs git in dir and returns its output, trimmed.
func git(dir string, args ...string) (string, error) {
	out, err := gitCmd(dir, args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// planCrew checks a start request (it comes from the brain, which has read
// other sessions' labels, so it's checked like any outside input) and
// works out where the crew member will work. Nothing is created yet.
func planCrew(agent, folder, name, task string) (*crewMember, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !crewName.MatchString(name) {
		return nil, fmt.Errorf("the crew name %q must be up to 20 lowercase letters, digits or dashes", name)
	}
	if strings.TrimSpace(task) == "" {
		return nil, errors.New("the task is empty")
	}
	if strings.HasPrefix(folder, "~/") {
		home, _ := os.UserHomeDir()
		folder = filepath.Join(home, folder[2:])
	}
	if !filepath.IsAbs(folder) {
		return nil, fmt.Errorf("the folder must be a full path, not %q", folder)
	}
	if fi, err := os.Stat(folder); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("there's no folder %s", folder)
	}
	top, err := git(folder, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("%s isn't in a git repo, so a crew member can't get its own copy", folder)
	}
	base, err := git(top, "rev-parse", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("%s has no commits yet", top)
	}
	m := &crewMember{name: name, task: task, agent: agent, repo: top, base: base, branch: "trackside/" + name,
		worktree: filepath.Join(dataDir(), "worktrees", filepath.Base(top)+"-"+name), state: crewAsking}
	if _, err := os.Stat(m.worktree); err == nil {
		return nil, fmt.Errorf("%s already exists; pick another name", tilde(m.worktree))
	}
	if _, err := git(top, "rev-parse", "--verify", "--quiet", "refs/heads/"+m.branch); err == nil {
		return nil, fmt.Errorf("the branch %s already exists; pick another name", m.branch)
	}
	return m, nil
}

// rules is how a crew member works, given to its agent with the task.
func (m *crewMember) rules() string {
	return fmt.Sprintf("You're a crew member started by the Conductor in Trackside. You work in your own git worktree, %s, "+
		"on the branch %s: a separate copy of the repo, so the person's own checkout is never touched. Stay inside it. "+
		"Do the task, then commit your work on this branch with a clear message. Never push. "+
		"Finish with a short summary of what you changed and anything you left undone.", m.worktree, m.branch)
}

// --- the App's side.

// crewMapEvent puts what a crew member did on the live map, as any agent's
// events are: through the events file, labels only.
// Its process id goes with them, as the hooks' do, so if Trackside dies
// without writing its goodbye, the live map still sees it's gone.
func (a *App) crewMapEvent(m *crewMember, kind, label string) {
	pid := 0
	if m.sess != nil {
		pid = m.sess.PID()
	}
	AppendEvent(Event{Time: time.Now(), Source: "crew", Agent: m.name, PID: pid, Name: "crew·" + m.name, Kind: kind, Label: label})
}

// crewHeard takes in one update from a crew member.
func (a *App) crewHeard(ev crewEvent) {
	m := a.crewNamed(ev.name)
	if m == nil {
		return
	}
	u := ev.u
	switch {
	case u.Step != "":
		a.crewMapEvent(m, KindStep, u.Step)
	case u.Ask != nil:
		m.state = crewWaiting
		a.asks = append(a.asks, &ask{at: time.Now(), crew: m.name, id: u.Ask.ID,
			title: fmt.Sprintf("crew·%s wants to use %s: %s", m.name, u.Ask.Tool, u.Ask.What),
			lines: []string{fmt.Sprintf("crew·%s wants to use %s:", m.name, u.Ask.Tool), u.Ask.What}})
		a.crewMapEvent(m, KindHeld, "")
	case u.Done != nil:
		m.result, m.state = *u.Done, crewFinished
		if u.Failed {
			m.state = crewFailed
		}
		a.dropAsks(m.name)
		a.crewMapEvent(m, KindRest, "")
		a.chat.lines = append(a.chat.lines, chatLine{"note", fmt.Sprintf("crew·%s %s. Ask the Conductor what it did.", m.name, m.state)})
	case u.Exited:
		if m.running() {
			m.state = crewStopped
		}
		a.dropAsks(m.name)
		a.crewMapEvent(m, KindBye, "")
	}
}

func (a *App) crewNamed(name string) *crewMember {
	name = strings.TrimPrefix(name, "crew·")
	for _, m := range a.crew {
		if m.name == name {
			return m
		}
	}
	return nil
}

// dropAsks forgets the questions of a crew member that's finished or gone.
func (a *App) dropAsks(name string) {
	keep := a.asks[:0]
	for _, q := range a.asks {
		if q.crew != name {
			keep = append(keep, q)
		}
	}
	a.asks = keep
}

// answer takes your y or n to the first question.
func (a *App) answer(yes bool) {
	q := a.asks[0]
	a.asks = a.asks[1:]
	if len(a.asks) > 0 { // the next question is only now on screen: its grace starts now
		a.asks[0].at = time.Now()
	}
	m := a.crewNamed(q.crew)
	if m == nil {
		return
	}
	if !q.start {
		if m.sess != nil {
			m.sess.Answer(q.id, yes)
		}
		m.state = crewWorking
		for _, o := range a.asks {
			if o.crew == m.name {
				m.state = crewWaiting // it asked something else too
			}
		}
		return
	}
	if !yes {
		m.state = crewDeclined
		return
	}
	if err := a.startCrew(m); err != nil {
		m.state, m.result = crewFailed, err.Error()
		a.chat.lines = append(a.chat.lines, chatLine{"note", "crew·" + m.name + " couldn't start: " + err.Error()})
	}
}

// startCrew makes the crew member's worktree and starts its agent there.
func (a *App) startCrew(m *crewMember) error {
	kind, ok := agents()[m.agent]
	if !ok {
		return fmt.Errorf("no agent called %q", m.agent)
	}
	if _, err := exec.LookPath(kind.command); err != nil { // before anything is made
		return fmt.Errorf("%s isn't installed: %v", kind.command, err)
	}
	if _, err := git(m.repo, "worktree", "add", "-b", m.branch, m.worktree, m.base); err != nil {
		return err
	}
	sess, err := kind.start(m.worktree, m.task, m.rules())
	if err != nil {
		return err
	}
	m.sess, m.state = sess, crewWorking
	a.crewMapEvent(m, KindHello, "")
	a.crewMapEvent(m, KindPrompt, "")
	go func(name string) {
		for u := range sess.Updates() {
			a.crewEvents <- crewEvent{name, u}
		}
	}(m.name)
	return nil
}

// stopCrew stops every crew member: on quitting, nobody is left working
// unwatched. Their lines leave the map too (nothing will report their end).
func (a *App) stopCrew() {
	for _, m := range a.crew {
		if m.sess != nil && m.running() {
			m.sess.Stop()
			m.state = crewStopped
			a.crewMapEvent(m, KindBye, "")
		}
	}
}

// crewRequest carries out one of the brain's crew tools.
func (a *App) crewRequest(op string, args map[string]string) (string, error) {
	switch op {
	case "start_crew":
		for _, m := range a.crew {
			if m.running() {
				return "", fmt.Errorf("one crew member at a time: crew·%s is %s", m.name, m.state)
			}
		}
		agent := strings.TrimSpace(args["agent"])
		if agent == "" {
			agent = "claude"
		}
		all := agents()
		kind, ok := all[agent]
		if !ok {
			return "", fmt.Errorf("no agent called %q; the ones you can start: %s", agent, strings.Join(agentNames(all), ", "))
		}
		m, err := planCrew(agent, args["folder"], args["name"], args["task"])
		if err != nil {
			return "", err
		}
		if a.crewNamed(m.name) != nil {
			return "", fmt.Errorf("there's already a crew·%s; pick another name", m.name)
		}
		a.crew = append(a.crew, m)
		a.asks = append(a.asks, &ask{at: time.Now(), crew: m.name, start: true,
			title: fmt.Sprintf("Start crew·%s (%s) in %s?", m.name, agent, filepath.Base(m.repo)),
			lines: []string{"Start a crew member?", "crew·" + m.name + ", using " + kind.desc, "repo: " + tilde(m.repo),
				"branch: " + m.branch + " (new)", "worktree: " + tilde(m.worktree),
				"It starts from the last commit, so uncommitted work isn't in it. " + kind.unasked,
				"task: " + m.task}})
		return fmt.Sprintf("Asked the person to confirm starting crew·%s; they see the folder, branch and task. Check the crew tool for their answer.", m.name), nil
	case "crew":
		var b strings.Builder
		for _, m := range a.crew {
			fmt.Fprintf(&b, "crew·%s · %s · %s · branch %s · %s\n", m.name, m.agent, filepath.Base(m.repo), m.branch, m.state)
		}
		if b.Len() == 0 {
			b.WriteString("No crew members yet.\n")
		}
		return b.String() + "Agents you can start: " + strings.Join(agentNames(agents()), ", "), nil
	case "crew_result":
		m := a.crewNamed(args["name"])
		if m == nil {
			return "", fmt.Errorf("no crew member %q", args["name"])
		}
		if m.running() {
			return fmt.Sprintf("crew·%s is %s; no result yet.", m.name, m.state), nil
		}
		out := fmt.Sprintf("crew·%s · %s\nIts last message: %s\n", m.name, m.state, m.result)
		if m.sess != nil { // it had a worktree
			if log, err := git(m.worktree, "log", "--oneline", m.base+"..HEAD"); err == nil && log != "" {
				out += "Commits on " + m.branch + ":\n" + log + "\n"
			}
			if st, err := git(m.worktree, "status", "--short"); err == nil && st != "" {
				out += "Not committed:\n" + st + "\n"
			}
			out += "Its worktree: " + tilde(m.worktree)
		}
		return out, nil
	case "stop_crew":
		m := a.crewNamed(args["name"])
		if m == nil {
			return "", fmt.Errorf("no crew member %q", args["name"])
		}
		if m.sess != nil && m.running() {
			m.sess.Stop()
		}
		a.dropAsks(m.name)
		if m.running() {
			m.state = crewStopped
		}
		return fmt.Sprintf("Stopped crew·%s. Its worktree and branch are kept.", m.name), nil
	}
	return "", fmt.Errorf("no tool %q", op)
}

func agentNames(m map[string]agentKind) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// crewReq is one of the brain's crew tool calls, carried from the socket to
// the main loop, which answers it on reply.
type crewReq struct {
	op    string
	args  map[string]string
	reply chan crewReply
}

type crewReply struct {
	Text  string `json:"text"`
	Error string `json:"error,omitempty"`
}

// listenCrew opens this window's socket for the brain's crew tools. Its
// name has this process's id in it, so two Trackside windows never answer
// each other's brain, and only you can connect to it.
func (a *App) listenCrew() error {
	if a.sock != "" {
		return nil
	}
	path := filepath.Join(dataDir(), fmt.Sprintf("crew-%d.sock", os.Getpid()))
	os.MkdirAll(dataDir(), 0o700)
	os.Remove(path) // one left by an earlier process with this id
	l, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	os.Chmod(path, 0o600)
	a.sock, a.listener = path, l
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return // closed
			}
			go func() {
				defer conn.Close()
				var req struct {
					Op   string            `json:"op"`
					Args map[string]string `json:"args"`
				}
				if json.NewDecoder(conn).Decode(&req) != nil {
					return
				}
				r := crewReq{req.Op, req.Args, make(chan crewReply, 1)}
				a.crewReqs <- r
				json.NewEncoder(conn).Encode(<-r.reply)
			}()
		}
	}()
	return nil
}

// closeCrew closes the socket, on quitting.
func (a *App) closeCrew() {
	if a.listener != nil {
		a.listener.Close()
		os.Remove(a.sock)
	}
	os.Remove(livePath()) // this window's live map: nobody reads it now
}

// handleCrewReq answers one of the brain's crew tool calls.
func (a *App) handleCrewReq(r crewReq) {
	text, err := a.crewRequest(r.op, r.args)
	reply := crewReply{Text: text}
	if err != nil {
		reply.Error = err.Error()
	}
	r.reply <- reply
}

// callCrew is the tool's side (in trackside mcp): it asks the app that
// started the brain, through that app's socket.
func callCrew(op string, args map[string]string) (string, error) {
	path := os.Getenv("TRACKSIDE_SOCKET")
	if path == "" {
		return "", errors.New("the crew isn't available: this brain wasn't started by Trackside")
	}
	conn, err := net.Dial("unix", path)
	if err != nil {
		return "", fmt.Errorf("can't reach Trackside (is it still running?): %v", err)
	}
	defer conn.Close()
	if err := json.NewEncoder(conn).Encode(map[string]any{"op": op, "args": args}); err != nil {
		return "", err
	}
	var r crewReply
	if err := json.NewDecoder(conn).Decode(&r); err != nil {
		return "", err
	}
	if r.Error != "" {
		return "", errors.New(r.Error)
	}
	return r.Text, nil
}

// gitCmd is git, run in dir.
func gitCmd(dir string, args ...string) *exec.Cmd {
	return exec.Command("git", append([]string{"-C", dir}, args...)...)
}
