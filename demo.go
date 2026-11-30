package main

import "time"

// Demo is a scripted stand-in for real agents. It produces exactly the
// events a real adapter would, so the demo shows every behaviour the live
// map has, within about half a minute:
//
//   - Planner, Coder, Tester, Researcher and Analyst work steadily.
//   - Reviewer stops for approval (press a, or it's approved after 10 s).
//   - Docs rests, wakes up, works a while, and rests again.
//   - Deployer disconnects, then comes back.
type Demo struct {
	clock    float64
	started  bool
	nextStep [8]float64
	every    [8]float64
	working  [8]bool

	heldAt, releaseAt float64 // Reviewer
	docsNext          float64 // Docs: next wake or rest
	deployNext        float64 // Deployer: next drop or return
	deployUp          bool

	// Start, when set, stamps events on the demo's own clock (snapshots run the
	// script faster than real time); otherwise they're stamped now.
	Start time.Time
}

var demoNames = []string{"planner", "coder", "reviewer", "tester", "researcher", "deployer", "analyst", "docs"}

func demoID(i int) string { return demoNames[i] }

func NewDemo() *Demo {
	d := &Demo{every: [8]float64{2.6, 1.0, 2.2, 2.8, 1.8, 2.4, 1.2, 2.0}}
	for i := range d.nextStep {
		d.nextStep[i] = 0.3 * float64(i)
	}
	d.heldAt, d.releaseAt = 1.5, 1e9
	d.docsNext, d.deployNext, d.deployUp = 5, 18, true
	return d
}

func (d *Demo) ev(i int, kind, reason string) Event {
	when := time.Now()
	if !d.Start.IsZero() {
		when = d.Start.Add(time.Duration(d.clock * float64(time.Second)))
	}
	return Event{Time: when, Source: "demo", Agent: demoID(i), Name: demoNames[i], Kind: kind, Reason: reason}
}

// Tick advances the script and returns the events it produced.
func (d *Demo) Tick(dt float64) []Event {
	d.clock += dt
	var out []Event
	if !d.started {
		d.started = true
		for i := range demoNames {
			out = append(out, d.ev(i, KindHello, "startup"))
			if i != 7 { // Docs starts at rest
				out = append(out, d.ev(i, KindPrompt, ""))
				d.working[i] = true
			}
		}
	}
	// Steady steps from every working agent.
	for i := range demoNames {
		if d.working[i] && d.clock >= d.nextStep[i] {
			out = append(out, d.ev(i, KindStep, ""))
			d.nextStep[i] = d.clock + d.every[i]
		}
	}
	// Reviewer: needs approval, is approved, works, needs it again.
	if d.clock >= d.heldAt {
		out = append(out, d.ev(2, KindHeld, ""))
		d.working[2] = false
		d.heldAt, d.releaseAt = 1e9, d.clock+10
	}
	if d.clock >= d.releaseAt {
		out = append(out, d.approve()...)
	}
	// Docs: rest 6 s, work 10 s.
	if d.clock >= d.docsNext {
		if d.working[7] {
			out = append(out, d.ev(7, KindRest, ""))
			d.docsNext = d.clock + 6
		} else {
			out = append(out, d.ev(7, KindPrompt, ""))
			d.nextStep[7] = d.clock + 0.4
			d.docsNext = d.clock + 10
		}
		d.working[7] = !d.working[7]
	}
	// Deployer: drops out for 7 s every 25 s.
	if d.clock >= d.deployNext {
		if d.deployUp {
			out = append(out, d.ev(5, KindBye, "other"))
			d.working[5] = false
			d.deployNext = d.clock + 7
		} else {
			out = append(out, d.ev(5, KindHello, "resume"), d.ev(5, KindPrompt, ""))
			d.working[5] = true
			d.nextStep[5] = d.clock + 1.2
			d.deployNext = d.clock + 18
		}
		d.deployUp = !d.deployUp
	}
	return out
}

// Approve stands in for a person answering the Reviewer's permission prompt.
func (d *Demo) approve() []Event {
	if d.releaseAt == 1e9 {
		return nil
	}
	d.releaseAt, d.heldAt = 1e9, d.clock+8
	d.working[2] = true
	d.nextStep[2] = d.clock + 0.3
	return []Event{d.ev(2, KindStepDone, "")}
}

// Approve is the a key on the demo map.
func (d *Demo) Approve() []Event { return d.approve() }
