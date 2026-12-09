package engine

import (
	"encoding/json"

	"auc/backend/internal/auction"
)

// tail is the in-memory end of the log: the last events, used by undo (DecideContext.Log)
// and by resume (their serialised LiveEvent). After a load only the events replayed past the
// snapshot have a LiveEvent; older ones serve undo only, and a resume before them gets a
// snapshot (m1-design §4.5, §6.2).
//
// It is bounded by count (TailSize) and by bytes (TailBytes): one lots.replace of 2,000
// lots is ~750 KB, so a count alone would let clear/undo spam hold gigabytes. Above the
// byte budget the oldest events go, but never below minKeep, so recent undo keeps working
// (review finding 4). Events whose ops are a single `reset` keep no LiveEvent: a resume
// across them gets a snapshot, which is no larger than the reset itself.
type tail struct {
	size, minKeep int
	budget        int
	bytes         int
	minResumeSeq  int64       // resumes with afterSeq <= minResumeSeq must receive a fresh snapshot
	entries       []tailEntry // ascending seq, consecutive
}

type tailEntry struct {
	event auction.Event
	live  json.RawMessage // dto.LiveEvent; nil when not available
	size  int             // approximate memory: stored event JSON + LiveEvent JSON
}

func newTail(size, budget, minKeep int) *tail {
	return &tail{size: size, budget: budget, minKeep: min(minKeep, size)}
}

// append adds an event; eventBytes is the size of its stored JSON.
func (t *tail) append(e auction.Event, live json.RawMessage, eventBytes int) {
	entry := tailEntry{event: e, live: live, size: eventBytes + len(live)}
	t.entries = append(t.entries, entry)
	t.bytes += entry.size
	drop := 0
	for n := len(t.entries); n-drop > t.size || (t.bytes > t.budget && n-drop > t.minKeep); drop++ {
		t.bytes -= t.entries[drop].size
	}
	if drop > 0 {
		// Copy down instead of reslicing forever, so the backing array does not grow.
		n := copy(t.entries, t.entries[drop:])
		clear(t.entries[n:])
		t.entries = t.entries[:n]
	}
}

// events returns the domain events, oldest first (read-only).
func (t *tail) events() []auction.Event {
	out := make([]auction.Event, len(t.entries))
	for i, e := range t.entries {
		out[i] = e.event
	}
	return out
}

// invalidateLive drops encoded LiveEvents through seq (keeping domain events for undo)
// and forces a fresh snapshot for any reconnect with afterSeq <= seq (for example after
// erasure, so pre-erasure nicknames or messages are neither replayed nor retained).
func (t *tail) invalidateLive(throughSeq int64) {
	if throughSeq > t.minResumeSeq {
		t.minResumeSeq = throughSeq
	}
	for i := range t.entries {
		if t.entries[i].event.Seq <= throughSeq && len(t.entries[i].live) > 0 {
			t.bytes -= len(t.entries[i].live)
			t.entries[i].size -= len(t.entries[i].live)
			t.entries[i].live = nil
		}
	}
}

// liveFrom returns the serialised events with seq > afterSeq, or ok=false when one of them
// has no LiveEvent (the caller then sends a snapshot). seq is the current seq.
func (t *tail) liveFrom(afterSeq, seq int64) ([]json.RawMessage, bool) {
	if afterSeq <= t.minResumeSeq {
		return nil, false
	}
	if afterSeq == seq {
		return nil, true
	}
	if len(t.entries) == 0 || afterSeq > seq {
		return nil, false
	}
	first := t.entries[0].event.Seq
	if afterSeq+1 < first || afterSeq+1-first > int64(len(t.entries)) {
		return nil, false // before the tail, or past it (never for a seq <= the current one)
	}
	out := make([]json.RawMessage, 0, seq-afterSeq)
	for _, e := range t.entries[afterSeq+1-first:] {
		if e.live == nil {
			return nil, false
		}
		out = append(out, e.live)
	}
	return out, true
}
