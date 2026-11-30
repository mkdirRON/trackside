package main

import (
	"os"
	"testing"
	"time"
)

func TestTailCatchesUpAndFollows(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	old := time.Now().Add(-48 * time.Hour)
	AppendEvent(Event{Time: old, Source: "x", Agent: "stale", Kind: KindHello})
	AppendEvent(Event{Source: "x", Agent: "a", Kind: KindHello})
	tail, recent := OpenTail(eventsPath(), 12*time.Hour)
	if len(recent) != 1 || recent[0].Agent != "a" {
		t.Fatalf("catch-up should skip old events, got %+v", recent)
	}
	if got := tail.Poll(); len(got) != 0 {
		t.Fatalf("nothing new yet, got %d", len(got))
	}
	// A line written in two parts is only read once it's complete.
	f, _ := os.OpenFile(eventsPath(), os.O_WRONLY|os.O_APPEND, 0o600)
	f.WriteString(`{"t":"` + time.Now().Format(time.RFC3339Nano) + `","src":"x","agent":"b",`)
	if got := tail.Poll(); len(got) != 0 {
		t.Fatalf("half a line shouldn't be read, got %+v", got)
	}
	f.WriteString(`"kind":"prompt"}` + "\n")
	f.Close()
	if got := tail.Poll(); len(got) != 1 || got[0].Agent != "b" || got[0].Kind != KindPrompt {
		t.Fatalf("got %+v", got)
	}
}

// Hooks run in the background, so lines may land out of order; each batch is
// put back in time order.
func TestPollSortsByTime(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	tail, _ := OpenTail(eventsPath(), time.Hour)
	now := time.Now()
	AppendEvent(Event{Time: now.Add(time.Second), Source: "x", Agent: "a", Kind: KindStepDone})
	AppendEvent(Event{Time: now, Source: "x", Agent: "a", Kind: KindStep})
	got := tail.Poll()
	if len(got) != 2 || got[0].Kind != KindStep {
		t.Fatalf("got %+v", got)
	}
}
