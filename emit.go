package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"
)

// emit lets any CLI agent appear on the map: anything that can run a
// command when it starts, takes a step, waits for approval, or finishes can
// call this. Claude Code does the same thing through its hooks.
//
//	trackside emit -agent my-session -name myproject -kind hello
//	trackside emit -agent my-session -kind step -label "Edit · main.go"
func emit(args []string) error {
	fs := flag.NewFlagSet("emit", flag.ContinueOnError)
	agent := fs.String("agent", "", "a stable id for this agent session (required)")
	name := fs.String("name", "", "what the map calls it (its folder, say)")
	kind := fs.String("kind", "", "what happened: "+strings.Join(kinds, ", ")+" (required)")
	label := fs.String("label", "", "a short label for a step, e.g. \"Edit · main.go\" — keep secrets out of it")
	reason := fs.String("reason", "", "detail: for bye, why it ended; for step_done, \"interrupt\" if cut short")
	pid := fs.Int("pid", 0, "the agent's process id, so Trackside notices if it dies without saying bye")
	source := fs.String("source", "emit", "which kind of agent this is")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: trackside emit -agent ID -kind KIND [-name NAME] [-label TEXT] [-reason TEXT] [-pid N]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *agent == "" || *kind == "" {
		fs.Usage()
		return errors.New("-agent and -kind are required")
	}
	valid := false
	for _, k := range kinds {
		valid = valid || k == *kind
	}
	if !valid {
		return fmt.Errorf("unknown -kind %q; use one of %s", *kind, strings.Join(kinds, ", "))
	}
	return AppendEvent(Event{Source: *source, Agent: *agent, Name: clip(*name, 20), Kind: *kind,
		Label: clip(*label, 24), Reason: *reason, PID: *pid})
}

var kinds = []string{KindHello, KindPrompt, KindStep, KindStepDone, KindHeld, KindRest, KindBye}
