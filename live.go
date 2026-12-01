package main

import (
	"math"
	"time"
)

// Agent states. Each one looks different by shape, not only colour, so it
// still reads in -calm mode and for colour-blind viewers:
//
//	resting       train at a platform, lights off (hollow)
//	working       train lit, moving one station per step, pulsing
//	held          train lit and stopped, a "needs approval" note beside it
//	disconnected  no train; the line turns dashed, like a suspended service
const (
	stateResting = "resting"
	stateWorking = "working"
	stateHeld    = "needs you"
	stateLost    = "disconnected"
)

const (
	burstTime  = 0.9              // seconds a one-off ripple takes
	maxPending = 3                // steps a train may fall behind before it skips ahead
	lostForget = 15 * time.Minute // a disconnected agent gives its line back after this
)

// Agent is one connected session (a Claude Code session, or any other CLI
// agent), riding one line of the map.
type Agent struct {
	Key      string // source + agent id
	PID      int
	Name     string
	Source   string
	State    string
	Since    time.Time // when State last changed
	Back     time.Time // when it last reconnected
	Greeted  time.Time // when it came on the map, or the Connect screen last pointed it out: the box says "connected" for a few seconds
	Pending  int       // steps not yet travelled
	LastStep string
	Prompted time.Time // when it was last given work
	labels   []string  // station names waiting for the next arrivals
}

func agentKey(e Event) string { return e.Source + ":" + e.Agent }

// Apply moves the scene on by one event. The rules, in order of surprise:
//   - "needs you" clears on the next step, step result, prompt or rest —
//     nothing fires when a person answers a permission prompt.
//   - An interrupted step returns the agent to rest (Stop doesn't fire on a
//     user interrupt).
//   - hello for a session already on the map (compact, clear, resume in
//     place) changes nothing; a working agent stays working.
//   - bye from /clear or /resume isn't a disconnection.
//   - An agent first seen mid-session (Trackside opened late) joins on its
//     first event, whatever it is.
func (sc *Scene) Apply(e Event) {
	now := e.Time
	if now.IsZero() {
		now = time.Now()
	}
	t := sc.trainFor(e)
	ensure := func() bool {
		if t == nil {
			t = sc.connect(e, now)
		}
		return t != nil
	}
	switch e.Kind {
	case KindHello:
		if !ensure() {
			return
		}
		if t.Agent.State == stateLost {
			sc.setState(t, stateResting, now)
		}
	case KindPrompt:
		if !ensure() {
			return
		}
		sc.setState(t, stateWorking, now)
		t.Agent.Prompted = now
	case KindStep:
		if !ensure() {
			return
		}
		sc.setState(t, stateWorking, now)
		a := t.Agent
		if a.Pending < maxPending {
			a.Pending++
			a.labels = append(a.labels, e.Label)
		} else if len(a.labels) > 0 { // too far behind: keep the newest name
			a.labels[len(a.labels)-1] = e.Label
		}
		if e.Label != "" {
			a.LastStep = e.Label
		}
	case KindStepDone:
		if t == nil {
			return
		}
		if e.Reason == "interrupt" {
			sc.setState(t, stateResting, now)
		} else if t.Agent.State == stateHeld {
			sc.setState(t, stateWorking, now)
		}
	case KindHeld:
		if !ensure() || t.Agent.State == stateLost {
			return
		}
		sc.setState(t, stateHeld, now)
	case KindRest:
		if t == nil || t.Agent.State == stateLost {
			return
		}
		sc.setState(t, stateResting, now)
	case KindBye:
		if t == nil {
			return
		}
		if e.Reason == "clear" || e.Reason == "resume" {
			if t.Agent.State != stateLost {
				sc.setState(t, stateResting, now)
			}
			return
		}
		sc.setState(t, stateLost, now)
	case KindClearMap:
		sc.ClearAgents()
	case KindLost:
		if t != nil {
			sc.setState(t, stateLost, now)
		}
	}
	if t != nil && t.Agent != nil {
		if e.Name != "" {
			t.Agent.Name = e.Name
		}
		if e.PID > 0 {
			t.Agent.PID = e.PID
		}
	}
}

// trainFor finds the train carrying this event's agent: by its id, or —
// only when /clear starts a new session inside the same running agent — by
// its process.
func (sc *Scene) trainFor(e Event) *Train {
	key := agentKey(e)
	for _, t := range sc.Trains {
		if t.Agent != nil && t.Agent.Key == key {
			return t
		}
	}
	if e.Kind == KindHello && e.Reason == "clear" && e.PID > 1 {
		// Only when the process runs a single session: Codex runs every
		// window's sessions in one shared process, and one window's /clear
		// mustn't take over another window's line.
		var match *Train
		for _, t := range sc.Trains {
			if a := t.Agent; a != nil && a.PID == e.PID && a.Source == e.Source && a.State != stateLost {
				if match != nil {
					return nil
				}
				match = t
			}
		}
		if match != nil {
			sc.lastLine[key] = sc.lineIndex(match)
			match.Agent.Key = key
			return match
		}
	}
	return nil
}

func (sc *Scene) lineIndex(t *Train) int {
	for i, x := range sc.Trains {
		if x == t {
			return i
		}
	}
	return -1
}

// connect puts a new agent on a line: the one it used last time if that's
// free, else the first free line, else the line of the agent that has been
// disconnected longest. With every line busy, it waits (Overflow).
func (sc *Scene) connect(e Event, now time.Time) *Train {
	key := agentKey(e)
	var t *Train
	if i, ok := sc.lastLine[key]; ok && sc.Trains[i].Agent == nil {
		t = sc.Trains[i]
	}
	for _, x := range sc.Trains {
		if t == nil && x.Agent == nil {
			t = x
		}
	}
	if t == nil {
		for _, x := range sc.Trains {
			if x.Agent.State == stateLost && (t == nil || x.Agent.Since.Before(t.Agent.Since)) {
				t = x
			}
		}
	}
	if t == nil {
		sc.Overflow++
		return nil
	}
	name := e.Name
	if name == "" {
		name = "agent"
	}
	t.Agent = &Agent{Key: key, PID: e.PID, Name: name, Source: e.Source, State: stateResting, Since: now, Greeted: now}
	t.S, t.at, t.moving, t.Dir, t.Fill = t.Stops[0], 0, false, 1, 0
	t.Burst = burstTime
	sc.lastLine[key] = sc.lineIndex(t)
	sc.Styles++ // the line goes into service
	return t
}

// setState changes an agent's state and starts the transition that goes
// with it: a ripple when it wakes, rests or comes back, and a restyle of
// its line when it disconnects or reconnects.
func (sc *Scene) setState(t *Train, s string, now time.Time) {
	a := t.Agent
	old := a.State
	if old == s {
		return
	}
	a.State, a.Since = s, now
	switch {
	case old == stateLost: // back again
		a.Back = now
		t.Burst = burstTime
		sc.Styles++
	case s == stateLost:
		a.Pending, a.labels, t.moving = 0, nil, false
		sc.Styles++
	case old == stateResting && s == stateWorking, // waking up
		old != stateResting && s == stateResting: // coming to rest
		t.Burst = burstTime
	}
	if s == stateResting { // finish the hop it's on, then stop
		a.Pending, a.labels = 0, nil
	}
}

// CheckAlive marks agents whose process has gone as disconnected (a crash
// or a closed terminal sends no goodbye), and frees lines whose agent has
// been gone a long time.
func (sc *Scene) CheckAlive(now time.Time, alive func(pid int) bool) {
	for _, t := range sc.Trains {
		a := t.Agent
		switch {
		case a == nil:
		case a.State != stateLost && a.PID > 0 && !alive(a.PID):
			sc.setState(t, stateLost, now)
		case a.State == stateLost && now.Sub(a.Since) > lostForget:
			t.Agent = nil
			sc.Styles++
		}
	}
}

// DropLost takes disconnected agents off the map. On launch, sessions that
// ended or died while Trackside was closed aren't worth showing.
func (sc *Scene) DropLost() {
	for _, t := range sc.Trains {
		if t.Agent != nil && t.Agent.State == stateLost {
			t.Agent = nil
			sc.Styles++
		}
	}
}

// ClearAgents takes every agent off the map, and forgets which line each
// ran on. One that's still running comes back on its next event.
func (sc *Scene) ClearAgents() {
	for _, t := range sc.Trains {
		if t.Agent != nil {
			t.Agent = nil
			sc.Styles++
		}
	}
	sc.lastLine = map[string]int{}
	sc.Overflow = 0
}

// Agents counts agents on the map, and how many of them are connected.
func (sc *Scene) Agents() (onMap, connected int) {
	for _, t := range sc.Trains {
		if t.Agent != nil {
			onMap++
			if t.Agent.State != stateLost {
				connected++
			}
		}
	}
	return
}

// LineStyle is how a line is drawn: "service" (an agent is on it),
// "suspended" (its agent disconnected), or "free" (no agent).
func (sc *Scene) LineStyle(i int) string {
	switch a := sc.Trains[i].Agent; {
	case a == nil:
		return "free"
	case a.State == stateLost:
		return "suspended"
	}
	return "service"
}

// Update moves time on: lights fade, ripples spread, and trains travel one
// station per step their agent has taken, naming each station as they reach
// it.
func (sc *Scene) Update(dt float64) {
	sc.T += dt
	for _, t := range sc.Trains {
		a := t.Agent
		if a == nil {
			continue
		}
		lit := 0.0
		if a.State == stateWorking || a.State == stateHeld {
			lit = 1
			t.phase += dt * t.PulseHz
		}
		t.Fill += clamp(lit-t.Fill, -dt*2, dt*2) // about half a second to fade
		t.Burst = math.Max(0, t.Burst-dt)
		if a.State == stateLost {
			continue
		}
		if !t.moving && a.Pending > 0 && a.State == stateWorking {
			n := t.at + int(t.Dir)
			if n < 0 || n >= len(t.Stops) {
				t.Dir = -t.Dir
				n = t.at + int(t.Dir)
			}
			if n >= 0 && n < len(t.Stops) {
				t.next, t.moving = n, true
				a.Pending--
			}
		}
		if !t.moving {
			continue
		}
		from, to := t.Stops[t.at], t.Stops[t.next]
		gap := math.Min(math.Abs(to-t.S), math.Abs(t.S-from)) // ease out of and into stations
		v := t.Speed * clamp(gap/25, 0.18, 1) * dt
		if to > t.S {
			t.S = math.Min(to, t.S+v)
		} else {
			t.S = math.Max(to, t.S-v)
		}
		if t.S == to { // arrived: name the station after the step that brought it here
			t.at, t.moving = t.next, false
			if len(a.labels) > 0 {
				if l := a.labels[0]; l != "" {
					t.StopStations[t.at].Label = l
				}
				a.labels = a.labels[1:]
			}
		}
	}
}

// ConnectedFrom counts the connected agents of one kind ("claude-code",
// "codex", ...).
func (sc *Scene) ConnectedFrom(source string) int {
	if sc == nil {
		return 0
	}
	n := 0
	for _, t := range sc.Trains {
		if a := t.Agent; a != nil && a.Source == source && a.State != stateLost {
			n++
		}
	}
	return n
}
