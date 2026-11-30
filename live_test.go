package main

import (
	"fmt"
	"testing"
	"time"
)

func ev(kind, reason string) Event {
	return Event{Source: "claude-code", Agent: "s1", Name: "proj", PID: 4242, Kind: kind, Reason: reason}
}

// Each case plays a sequence of events and checks where the agent ends up.
func TestAgentStates(t *testing.T) {
	cases := []struct {
		name   string
		events []Event
		want   string
	}{
		{"hello connects at rest", []Event{ev(KindHello, "startup")}, stateResting},
		{"prompt starts work", []Event{ev(KindHello, "startup"), ev(KindPrompt, "")}, stateWorking},
		{"stop rests", []Event{ev(KindPrompt, ""), ev(KindRest, "")}, stateResting},
		{"first event mid-session still joins", []Event{ev(KindStep, "")}, stateWorking},

		// "needs you" must clear even though nothing fires when a person answers.
		{"held clears on step result", []Event{ev(KindPrompt, ""), ev(KindHeld, ""), ev(KindStepDone, "")}, stateWorking},
		{"held clears on next step", []Event{ev(KindPrompt, ""), ev(KindHeld, ""), ev(KindStep, "")}, stateWorking},
		{"held clears on new prompt", []Event{ev(KindHeld, ""), ev(KindPrompt, "")}, stateWorking},
		{"held clears on stop", []Event{ev(KindPrompt, ""), ev(KindHeld, ""), ev(KindRest, "")}, stateResting},

		// Stop doesn't fire on a user interrupt: an interrupted step means rest.
		{"interrupt rests", []Event{ev(KindPrompt, ""), ev(KindStep, ""), ev(KindStepDone, "interrupt")}, stateResting},
		{"ordinary step result keeps working", []Event{ev(KindPrompt, ""), ev(KindStep, ""), ev(KindStepDone, "")}, stateWorking},

		// SessionStart also fires for compaction and /clear.
		{"compact doesn't reset work", []Event{ev(KindPrompt, ""), ev(KindHello, "compact")}, stateWorking},
		{"clear isn't a disconnect", []Event{ev(KindPrompt, ""), ev(KindBye, "clear")}, stateResting},
		{"resume isn't a disconnect", []Event{ev(KindPrompt, ""), ev(KindBye, "resume")}, stateResting},

		{"exit disconnects", []Event{ev(KindPrompt, ""), ev(KindBye, "prompt_input_exit")}, stateLost},
		{"held can't revive a lost agent", []Event{ev(KindPrompt, ""), ev(KindBye, "other"), ev(KindHeld, "")}, stateLost},
		{"rest can't revive a lost agent", []Event{ev(KindPrompt, ""), ev(KindBye, "other"), ev(KindRest, "")}, stateLost},
		{"hello reconnects", []Event{ev(KindPrompt, ""), ev(KindBye, "other"), ev(KindHello, "resume")}, stateResting},
		{"prompt reconnects", []Event{ev(KindPrompt, ""), ev(KindBye, "other"), ev(KindPrompt, "")}, stateWorking},
	}
	for _, c := range cases {
		sc := NewScene()
		for _, e := range c.events {
			sc.Apply(e)
		}
		if got := sc.Trains[0].Agent; got == nil || got.State != c.want {
			st := "no agent"
			if got != nil {
				st = got.State
			}
			t.Errorf("%s: got %q, want %q", c.name, st, c.want)
		}
	}
}

// Two sessions that happen to report the same process (a shared parent, or
// pid 1) must still get a line each.
func TestSamePIDDifferentSessionsStaySeparate(t *testing.T) {
	sc := NewScene()
	for _, id := range []string{"x", "y"} {
		for _, pid := range []int{1, 777} {
			e := ev(KindPrompt, "")
			e.Agent, e.PID = id+fmt.Sprint(pid), pid
			sc.Apply(e)
		}
	}
	if onMap, _ := sc.Agents(); onMap != 4 {
		t.Fatalf("got %d agents, want 4", onMap)
	}
}

func TestLaunchDropsDeadSessions(t *testing.T) {
	sc := NewScene()
	sc.Apply(ev(KindPrompt, ""))
	sc.CheckAlive(time.Now(), func(int) bool { return false })
	sc.DropLost()
	if onMap, _ := sc.Agents(); onMap != 0 || sc.LineStyle(0) != "free" {
		t.Fatal("a session that died while Trackside was closed should not be on the map")
	}
}

// /clear starts a new session id inside the same running Claude Code: it
// should stay on its line, not appear as a second agent.
func TestNewSessionSameProcessKeepsLine(t *testing.T) {
	sc := NewScene()
	sc.Apply(ev(KindPrompt, ""))
	e := ev(KindHello, "clear")
	e.Agent = "s2"
	sc.Apply(e)
	if onMap, _ := sc.Agents(); onMap != 1 {
		t.Fatalf("got %d agents on the map, want 1", onMap)
	}
	if sc.Trains[0].Agent.Key != "claude-code:s2" {
		t.Fatalf("line 0 carries %q", sc.Trains[0].Agent.Key)
	}
}

func TestCrashNoticedAndLineReused(t *testing.T) {
	sc := NewScene()
	sc.Apply(ev(KindPrompt, ""))
	now := time.Now()
	sc.CheckAlive(now, func(int) bool { return false })
	if s := sc.Trains[0].Agent.State; s != stateLost {
		t.Fatalf("crashed agent is %q, want disconnected", s)
	}
	if sc.LineStyle(0) != "suspended" {
		t.Fatalf("its line is %q, want suspended", sc.LineStyle(0))
	}
	sc.CheckAlive(now.Add(lostForget+time.Minute), func(int) bool { return false })
	if sc.Trains[0].Agent != nil || sc.LineStyle(0) != "free" {
		t.Fatal("a long-gone agent should give its line back")
	}
}

func TestEachAgentGetsItsOwnLineAndComesBackToIt(t *testing.T) {
	sc := NewScene()
	for _, id := range []string{"a", "b", "c"} {
		e := ev(KindHello, "startup")
		e.Agent, e.PID = id, 0
		sc.Apply(e)
	}
	if onMap, _ := sc.Agents(); onMap != 3 {
		t.Fatalf("got %d agents, want 3", onMap)
	}
	bye := ev(KindBye, "other")
	bye.Agent, bye.PID = "b", 0
	sc.Apply(bye)
	back := ev(KindHello, "resume")
	back.Agent, back.PID = "b", 0
	sc.Apply(back)
	if a := sc.Trains[1].Agent; a == nil || a.Key != "claude-code:b" || a.State != stateResting {
		t.Fatal("agent b should be back on line 1, resting")
	}
}

// Trains travel one station per step and name each station on arrival.
func TestStepsMoveTrainAndNameStations(t *testing.T) {
	sc := NewScene()
	sc.ClearLabels()
	sc.Apply(ev(KindPrompt, ""))
	step := ev(KindStep, "")
	step.Label = "Edit · main.go"
	sc.Apply(step)
	for i := 0; i < 200; i++ {
		sc.Update(1.0 / 60)
	}
	tr := sc.Trains[0]
	if tr.at != 1 || tr.moving {
		t.Fatalf("train at stop %d (moving %v), want stopped at stop 1", tr.at, tr.moving)
	}
	if got := tr.StopStations[1].Label; got != "Edit · main.go" {
		t.Fatalf("station named %q", got)
	}
	if tr.Fill < 0.99 {
		t.Fatalf("a working train's lights should be on, fill %.2f", tr.Fill)
	}
	sc.Apply(ev(KindRest, ""))
	for i := 0; i < 60; i++ {
		sc.Update(1.0 / 60)
	}
	if tr.Fill > 0.01 {
		t.Fatalf("a resting train's lights should be off, fill %.2f", tr.Fill)
	}
}

// The demo should show every state within its first half-minute.
func TestDemoShowsEveryState(t *testing.T) {
	sc := NewScene()
	d := NewDemo()
	seen := map[string]bool{}
	for t := 0.0; t < 30; t += 1.0 / 30 {
		for _, e := range d.Tick(1.0 / 30) {
			sc.Apply(e)
		}
		sc.Update(1.0 / 30)
		for _, tr := range sc.Trains {
			if tr.Agent != nil {
				seen[tr.Agent.State] = true
			}
		}
	}
	for _, s := range []string{stateResting, stateWorking, stateHeld, stateLost} {
		if !seen[s] {
			t.Errorf("demo never showed %q", s)
		}
	}
}

// Codex runs every window's sessions in one shared process. A /clear in one
// window starts a new session there, and must not take over a line that
// belongs to another window.
func TestClearInASharedProcessGetsItsOwnLine(t *testing.T) {
	sc := NewScene()
	for _, id := range []string{"win1", "win2"} {
		sc.Apply(Event{Source: "codex", Agent: id, Name: id, PID: 900, Kind: KindPrompt})
	}
	sc.Apply(Event{Source: "codex", Agent: "win1-cleared", Name: "win1", PID: 900, Kind: KindHello, Reason: "clear"})
	keys := map[string]bool{}
	for _, tr := range sc.Trains {
		if tr.Agent != nil {
			keys[tr.Agent.Key] = true
		}
	}
	if !keys["codex:win1"] || !keys["codex:win2"] || !keys["codex:win1-cleared"] {
		t.Fatalf("each session should keep its own line; lines carry %v", keys)
	}
}
