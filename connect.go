package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// The Connect screen sets up an agent's hooks without leaving Trackside.
// It lists the agents Trackside knows and how each stands, shows what
// connecting one changes, saves only on y (with a backup, as trackside setup
// does), then waits for the agent's first signal, so you know it worked.
// It sets up hooks for every project; one project at a time is still
// trackside setup's -project.

// connectAgents are the agents the Connect screen offers, in order.
var connectAgents = []hookAgent{claudeAgent, codexAgent}

// Steps of the Connect screen.
const (
	stepList    = "list"    // the agents and how each stands
	stepConfirm = "confirm" // what connecting (or disconnecting) one changes: y saves
	stepWaiting = "waiting" // saved: waiting for the agent's first signal
	stepHeard   = "heard"   // the signal came: the agent is on the map
	stepRemoved = "removed" // disconnected
	stepFailed  = "failed"  // something went wrong, and the settings file is as it was
)

type connectState struct {
	step    string
	sel     int  // the row highlighted in the list: an agent, or (after them) disconnecting all
	remove  bool // the confirm card is for disconnecting
	all     bool // ...every agent that's set up, with plans
	plans   []hookChange
	details bool       // the confirm card shows the details of the change
	plan    hookChange // the change on the confirm card (worked out again on saving)
	heard   string     // who turned up: "planner, on line M"
	heardAt string     // ...its key, to point it out on the map
	note    string     // anything to know before saving (worked out with the plan, not every frame)
	err     string
	status  []agentStatus // how each agent stands: read on opening the screen and after each change, not every frame
}

// agentStatus is how one agent stands on this Mac.
type agentStatus struct {
	found bool // its command is on the PATH, or its settings folder exists
	setUp bool // its settings name Trackside's hooks
}

func agentStatusOf(ag hookAgent) agentStatus {
	home, _ := os.UserHomeDir()
	_, err := exec.LookPath(ag.command)
	found := err == nil
	if fi, err := os.Stat(filepath.Dir(ag.userFile(home))); err == nil && fi.IsDir() {
		found = true
	}
	return agentStatus{found: found, setUp: ag.installed()}
}

// openConnect shows the Connect screen's list, with each agent's status
// read afresh.
func (a *App) openConnect() {
	a.screen = screenConnect
	a.conn = connectState{step: stepList, sel: a.conn.sel}
	a.refreshStatus()
}

// refreshStatus reads how each agent stands, and keeps the highlighted row
// on the list.
func (a *App) refreshStatus() {
	a.conn.status = a.conn.status[:0]
	for _, ag := range connectAgents {
		a.conn.status = append(a.conn.status, agentStatusOf(ag))
	}
	if a.conn.sel >= a.listRows() {
		a.conn.sel = 0
	}
}

// listRows is how many rows the list has: the agents, then "Disconnect
// all agents" when any is set up.
func (a *App) listRows() int {
	for _, st := range a.conn.status {
		if st.setUp {
			return len(connectAgents) + 1
		}
	}
	return len(connectAgents)
}

// allSelected says whether "Disconnect all agents" is highlighted.
func (a *App) allSelected() bool { return a.conn.sel == len(connectAgents) }

// connectKey handles a key on the Connect screen. It reports whether to quit
// and whether the screen needs laying out again.
func (a *App) connectKey(key string) (quit, relayout bool) {
	if len(a.conn.status) != len(connectAgents) { // shown without going through the menu
		a.openConnect()
	}
	c := &a.conn
	back := key == "esc" || key == "b"
	switch c.step {
	case stepList:
		n := a.listRows()
		switch {
		case key == "up" || key == "k":
			c.sel = (c.sel + n - 1) % n
		case key == "down" || key == "j":
			c.sel = (c.sel + 1) % n
		case (key == "enter" || key == "d") && a.allSelected():
			a.planAll()
		case key == "enter":
			a.planConnect(false)
		case key == "d" && c.status[c.sel].setUp:
			a.planConnect(true)
		case back:
			a.screen = screenMenu
		}
	case stepConfirm:
		switch {
		case key == "y" && c.all: // only y saves
			a.saveAll()
		case key == "y":
			a.saveConnect()
		case key == "v" && !c.remove:
			c.details = !c.details
		case back || key == "n":
			c.step = stepList
		}
	case stepHeard:
		switch {
		case key == "enter":
			a.screen, a.sc = screenMap, a.live
			for _, t := range a.live.Trains { // point it out: the box says "connected" for a few seconds
				if t.Agent != nil && t.Agent.Key == c.heardAt {
					t.Agent.Greeted = time.Now()
				}
			}
			return false, true
		case back:
			a.openConnect()
		}
	case stepWaiting:
		if back {
			a.openConnect()
		}
	default: // removed, failed
		if back || key == "enter" {
			a.openConnect()
		}
	}
	return false, false
}

// planConnect works out what connecting (or disconnecting) the highlighted
// agent changes, for the confirm card. Nothing is saved yet.
func (a *App) planConnect(remove bool) {
	ag := connectAgents[a.conn.sel]
	home, _ := os.UserHomeDir()
	p, err := planHooks(ag, ag.userFile(home), remove)
	if err != nil {
		a.conn.plan.ag, a.conn.plan.path = ag, ag.userFile(home)
		a.failConnect(err)
		return
	}
	a.conn.plan, a.conn.remove, a.conn.details, a.conn.step = p, remove, false, stepConfirm
	a.conn.all, a.conn.note = false, ""
	if !remove {
		a.conn.note = untilde(ag.note(p.path))
	}
}

// saveConnect saves the change on the confirm card. The file is read again
// first (the agent may have changed its settings while the card was open),
// and the change worked out from what's there now.
func (a *App) saveConnect() {
	c := &a.conn
	p, err := planHooks(c.plan.ag, c.plan.path, c.remove)
	switch {
	case err != nil:
	case len(p.events) == 0 && !c.remove: // already set up: refresh the copy the hooks run
		err = installSelf(installedBinary())
	case len(p.events) > 0:
		err = p.apply()
	}
	if err != nil {
		a.failConnect(err)
		return
	}
	c.plan = p
	c.step = stepWaiting
	if c.remove {
		c.step = stepRemoved
	}
	a.refreshStatus()
}

// planAll works out taking Trackside's hooks out of every agent that's set
// up, for the confirm card. Nothing is saved yet.
func (a *App) planAll() {
	home, _ := os.UserHomeDir()
	var plans []hookChange
	for i, ag := range connectAgents {
		if !a.conn.status[i].setUp {
			continue
		}
		p, err := planHooks(ag, ag.userFile(home), true)
		if err != nil {
			a.conn.plan.ag, a.conn.plan.path = ag, ag.userFile(home)
			a.failConnect(err)
			return
		}
		plans = append(plans, p)
	}
	a.conn.plans, a.conn.all, a.conn.remove, a.conn.details, a.conn.step = plans, true, true, false, stepConfirm
}

// saveAll disconnects every agent on the confirm card, one file at a time,
// each read again first. If one fails, the ones before it stay
// disconnected, and the card says so.
func (a *App) saveAll() {
	c := &a.conn
	var done []string
	for i, old := range c.plans {
		p, err := planHooks(old.ag, old.path, true)
		if err == nil && len(p.events) > 0 {
			err = p.apply()
		}
		if err != nil {
			c.plan = old
			if len(done) > 0 {
				err = fmt.Errorf("%s disconnected, but not %s: %w", strings.Join(done, " and "), old.ag.product, err)
			}
			a.refreshStatus()
			a.failConnect(err)
			return
		}
		c.plans[i] = p
		done = append(done, old.ag.product)
	}
	c.step = stepRemoved
	a.refreshStatus()
}

func (a *App) failConnect(err error) {
	a.conn.err, a.conn.step = untilde(err.Error()), stepFailed
}

// untilde writes paths in your home folder within text as ~/...
func untilde(text string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		text = strings.ReplaceAll(text, home+string(filepath.Separator), "~"+string(filepath.Separator))
	}
	return text
}

// heard notes an event from the agents. While the Connect screen waits for
// one from the agent just connected, it's the sign that everything works.
func (a *App) heard(e Event) {
	c := &a.conn
	if a.screen != screenConnect || c.step != stepWaiting || e.Source != c.plan.ag.source {
		return
	}
	c.heard, c.heardAt = "", agentKey(e)
	for _, t := range a.live.Trains {
		if t.Agent != nil && t.Agent.Key == agentKey(e) {
			c.heard = fmt.Sprintf("%s, on line %s", t.Agent.Name, t.Line.Code)
		}
	}
	c.step = stepHeard
}

// connectRows are the Connect card's rows, none wider than width: each as
// plain text and with its colours.
func (a *App) connectRows(th Theme, width int) [][2]string {
	if len(a.conn.status) != len(connectAgents) { // shown without going through the menu
		a.openConnect()
	}
	c := &a.conn
	bold, faint, text := "\x1b[1m", fgSeq(th.Faint), fgSeq(th.Label)
	accent := fgSeq(a.sc.Lines[0].Color)
	var rows [][2]string
	add := func(plain, styled string) { rows = append(rows, [2]string{plain, styled}) }
	para := func(s, style string) {
		for _, l := range wrap(s, width) {
			add(l, style+l)
		}
	}
	title := func(s string) { para(s, text+bold) }
	done := func(s string) { add("✓ "+s, accent+bold+"✓ "+text+s) }
	keys := func(s string) {
		add("", "")
		add(s, faint+s)
	}
	ag := c.plan.ag
	path := tilde(c.plan.path)

	switch c.step {
	case stepList:
		title("Connect an agent")
		add("", "")
		row := func(i int, s string) {
			if i == c.sel {
				add("▸ "+s, accent+bold+"▸ "+text+s)
			} else {
				add("  "+s, faint+"  "+s)
			}
		}
		for i, ag := range connectAgents {
			row(i, ag.product+strings.Repeat(" ", max(1, 14-utf8.RuneCountInString(ag.product)))+a.agentStatusText(i))
		}
		if a.listRows() > len(connectAgents) {
			row(len(connectAgents), "Disconnect all agents")
		}
		add("", "")
		para("Other agents: trackside emit -help", faint)
		if a.allSelected() {
			keys("enter disconnect all · esc back")
		} else {
			keys("enter connect · d disconnect · esc back")
		}

	case stepConfirm:
		switch {
		case c.all && len(c.plans) == 0:
			title("Nothing to disconnect.")
			add("", "")
			para("No agent has Trackside's hooks.", text)
			keys("esc back")
		case c.all:
			title("Disconnect all agents?")
			add("", "")
			para("Takes Trackside's hooks out of:", text)
			for _, p := range c.plans {
				item := fmt.Sprintf("%s (%d hooks)", tilde(p.path), len(p.events))
				if utf8.RuneCountInString(item)+2 <= width {
					add("  "+item, text+"  "+item)
				} else {
					para(item, text)
				}
			}
			para("A backup of each file is kept.", text)
			add("", "")
			para("New sessions won't show on the map. To take the lines off it too, choose Clear the live map on the menu.", faint)
			keys("y disconnect all · esc cancel")
		case c.remove:
			title("Disconnect " + ag.product + "?")
			add("", "")
			para(fmt.Sprintf("Takes Trackside's %d hooks out of %s. A backup of the file is kept.", len(c.plan.events), path), text)
			add("", "")
			para("New sessions won't show on the map.", faint)
			keys("y disconnect · esc cancel")
		case len(c.plan.events) == 0:
			title(ag.product + " is set up.")
			add("", "")
			para(fmt.Sprintf("Its hooks are in %s. Press y to refresh the copy of Trackside they run, then wait for a signal from %s to check it all works.", path, ag.product), text)
			keys("y refresh and check · esc back")
		default:
			title("Connect " + ag.product + "?")
			add("", "")
			what := fmt.Sprintf("Adds %d hooks to %s. A backup of the file is kept.", len(c.plan.events), path)
			if len(c.plan.old) == 0 {
				what = fmt.Sprintf("Creates %s with %d hooks.", path, len(c.plan.events))
			}
			para(what, text)
			add("", "")
			// The details take the place of the rest, so the card still
			// fits a 24-row window.
			if c.details {
				para("Events: "+strings.Join(c.plan.events, ", "), faint)
				para("Runs: "+tilde(installedBinary())+" "+ag.marker(), faint)
				if len(c.plan.old) > 0 {
					para("The backup goes next to it, ending "+strings.TrimPrefix(c.plan.backup, c.plan.path)+".", faint)
				}
			} else {
				para("They record the session, folder, tool name and a short label, never prompts, commands or replies.", faint)
				if ag.name == "codex" {
					add("", "")
					para("Codex then asks you to trust them: run /hooks in Codex.", text)
				}
			}
			if c.note != "" {
				add("", "")
				para(c.note, faint)
			}
			if c.details {
				keys("y connect · v hide details · esc cancel")
			} else {
				keys("y connect · v details · esc cancel")
			}
		}

	case stepWaiting:
		done(ag.product + " is connected.")
		add("", "")
		if ag.name == "codex" {
			para("Now trust the hooks in Codex: run /hooks there and approve Trackside's. Then give Codex a prompt.", text)
		} else {
			para("Start "+ag.product+" in any folder. (A session that was already open may need restarting.)", text)
		}
		add("", "")
		wait := "Waiting for its first signal "
		add(wait+spinner(), faint+wait+accent+spinner())
		keys("esc back")

	case stepHeard:
		done("Signal received.")
		add("", "")
		who := ag.product + " is on the map."
		if c.heard != "" {
			who = fmt.Sprintf("%s is on the map: %s.", ag.product, c.heard)
		}
		para(who, text)
		keys("enter open the live map · esc back")

	case stepRemoved:
		if c.all {
			var paths []string
			for _, p := range c.plans {
				paths = append(paths, tilde(p.path))
			}
			done("All agents are disconnected.")
			add("", "")
			if len(paths) > 0 {
				para("Trackside's hooks are out of "+strings.Join(paths, " and ")+". The files as they were are kept next to them.", text)
			}
			keys("esc back")
			break
		}
		done(ag.product + " is disconnected.")
		add("", "")
		if len(c.plan.events) == 0 {
			para(fmt.Sprintf("Trackside's hooks weren't in %s, so nothing changed.", path), text)
		} else {
			para(fmt.Sprintf("Trackside's hooks are out of %s. The file as it was is kept next to it.", path), text)
		}
		keys("esc back")

	case stepFailed:
		title("That didn't work.")
		add("", "")
		para(c.err, fgSeq(alarm))
		add("", "")
		if c.plan.path != "" {
			para(path+" was left as it was.", faint)
		}
		keys("esc back")
	}
	return rows
}

// agentStatusText says how agent i stands, for the list.
func (a *App) agentStatusText(i int) string {
	ag, st := connectAgents[i], a.conn.status[i]
	n := a.live.ConnectedFrom(ag.source)
	switch {
	case st.setUp && n == 1:
		return "connected · 1 session"
	case st.setUp && n > 1:
		return fmt.Sprintf("connected · %d sessions", n)
	case st.setUp && ag.name == "codex":
		return "set up (trust with /hooks)"
	case st.setUp:
		return "set up"
	case st.found:
		return "found · not connected"
	}
	return "not found"
}

// spinner is a small turning wheel, to show something is being waited for.
func spinner() string {
	frames := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
	return string(frames[time.Now().UnixMilli()/100%int64(len(frames))])
}

// tilde writes a path in your home folder as ~/...
func tilde(path string) string {
	home, err := os.UserHomeDir()
	if err == nil && home != "" && strings.HasPrefix(path, home+string(filepath.Separator)) {
		return "~" + path[len(home):]
	}
	return path
}

// wrap breaks text into lines no wider than width, at spaces. A word wider
// than a line (a long path) is cut.
func wrap(text string, width int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(text) {
		for utf8.RuneCountInString(word) > width {
			if line != "" {
				lines = append(lines, line)
				line = ""
			}
			r := []rune(word)
			lines = append(lines, string(r[:width]))
			word = string(r[width:])
		}
		switch {
		case line == "":
			line = word
		case utf8.RuneCountInString(line)+1+utf8.RuneCountInString(word) <= width:
			line += " " + word
		default:
			lines = append(lines, line)
			line = word
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}
