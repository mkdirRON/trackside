package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// Event is the one thing every agent adapter produces, whatever the agent.
// Claude Code's hooks are translated into these; any other CLI agent can
// write them too (trackside emit). Keep it small and never put prompts,
// commands or file contents in it — only a short label.
type Event struct {
	Time   time.Time `json:"t"`
	Source string    `json:"src"`              // "claude-code", "emit", "demo"
	Agent  string    `json:"agent"`            // a stable id for the session
	PID    int       `json:"pid,omitempty"`    // the agent's process, to notice crashes
	Name   string    `json:"name,omitempty"`   // what the map calls it
	Kind   string    `json:"kind"`             // one of the Kind constants
	Label  string    `json:"label,omitempty"`  // short and safe: "Edit · main.go"
	Reason string    `json:"reason,omitempty"` // detail for hello/bye/step_done
}

// Event kinds.
const (
	KindHello    = "hello"     // a session started or resumed
	KindPrompt   = "prompt"    // it was given work
	KindStep     = "step"      // it started a step (a tool call)
	KindStepDone = "step_done" // a step finished (Reason "interrupt" if cut short)
	KindHeld     = "held"      // it's waiting for a person to approve something
	KindRest     = "rest"      // it finished and is waiting for its next task
	KindBye      = "bye"       // the session ended (Reason says how)
	KindLost     = "lost"      // its process vanished without saying goodbye

	// KindClearMap is Trackside's own, never an agent's: you cleared the
	// live map. Every agent before it is forgotten, on screen and when the
	// events file is replayed at launch.
	KindClearMap = "clear_map"
)

// dataDir is where Trackside keeps its files: ~/.trackside, private to you.
func dataDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.TempDir()
	}
	return filepath.Join(home, ".trackside")
}

func eventsPath() string { return filepath.Join(dataDir(), "events.jsonl") }

// AppendEvent adds one event to the events file. Each event is one short
// line written in a single call, so agents writing at the same time don't
// interleave.
func AppendEvent(e Event) error {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	if err := os.MkdirAll(dataDir(), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(eventsPath(), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n'))
	return err
}

// Tail follows the events file. Trackside doesn't need to be running when
// agents work: on start it replays recent events to catch up.
type Tail struct {
	path    string
	off     int64
	partial []byte
}

// maxEventsFile is when the file is set aside and a fresh one started.
const maxEventsFile = 4 << 20

// OpenTail replays events newer than `since` and then follows new ones.
func OpenTail(path string, since time.Duration) (*Tail, []Event) {
	t := &Tail{path: path}
	out, size := recentEvents(path, since)
	t.off = size
	if size > maxEventsFile { // start a fresh file; agents recreate it on next write
		os.Rename(path, path+".1")
		t.off = 0
	}
	return t, out
}

// recentEvents reads the events newer than `since`, and how big the file
// is. It only reads (OpenTail is the one that sets a full file aside).
func recentEvents(path string, since time.Duration) ([]Event, int64) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0
	}
	defer f.Close()
	info, _ := f.Stat()
	size := info.Size()
	start := max(0, size-(1<<20)) // the last megabyte is plenty to catch up
	f.Seek(start, io.SeekStart)
	data, _ := io.ReadAll(f)
	if start > 0 { // skip the partial first line
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		}
	}
	cutoff := time.Now().Add(-since)
	var out []Event
	for _, e := range parseEvents(data) {
		if e.Time.After(cutoff) {
			out = append(out, e)
		}
	}
	return out, size
}

// Poll returns events written since the last call, oldest first. Hooks run
// in the background, so lines can land slightly out of order; sorting by
// time puts each batch back in order.
func (t *Tail) Poll() []Event {
	f, err := os.Open(t.path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil
	}
	if info.Size() < t.off { // the file was replaced
		t.off, t.partial = 0, nil
	}
	if info.Size() == t.off {
		return nil
	}
	f.Seek(t.off, io.SeekStart)
	data, _ := io.ReadAll(f)
	t.off += int64(len(data))
	data = append(t.partial, data...)
	t.partial = nil
	if i := bytes.LastIndexByte(data, '\n'); i < len(data)-1 { // keep an unfinished line for next time
		t.partial = append([]byte(nil), data[i+1:]...)
		data = data[:i+1]
	}
	return parseEvents(data)
}

func parseEvents(data []byte) []Event {
	var out []Event
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var e Event
		// Every event is about an agent, except the map being cleared.
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Kind != "" && (e.Agent != "" || e.Kind == KindClearMap) {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.Before(out[j].Time) })
	return out
}
