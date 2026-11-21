package engine

import (
	"encoding/json"

	"auc/backend/internal/auction"
)

// tail is the in-memory end of the log: the last N events, used by undo (DecideContext.Log)
// and by resume (their serialised LiveEvent). After a load only the events replayed past the
// snapshot have a LiveEvent; older ones serve undo only, and a resume before them gets a
// snapshot (m1-design §4.5, §6.2).
type tail struct {
	size    int
	entries []tailEntry // ascending seq, consecutive
}

type tailEntry struct {
	event auction.Event
	live  json.RawMessage // dto.LiveEvent; nil when not available
}

func newTail(size int) *tail { return &tail{size: size} }

func (t *tail) append(e auction.Event, live json.RawMessage) {
	t.entries = append(t.entries, tailEntry{event: e, live: live})
	if over := len(t.entries) - t.size; over > 0 {
		// Copy down instead of reslicing forever, so the backing array does not grow.
		n := copy(t.entries, t.entries[over:])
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

// liveFrom returns the serialised events with seq > afterSeq, or ok=false when one of them
// has no LiveEvent (the caller then sends a snapshot). seq is the current seq.
func (t *tail) liveFrom(afterSeq, seq int64) ([]json.RawMessage, bool) {
	if afterSeq == seq {
		return nil, true
	}
	if len(t.entries) == 0 || afterSeq > seq {
		return nil, false
	}
	first := t.entries[0].event.Seq
	if afterSeq+1 < first {
		return nil, false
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

func (t *tail) reset() { t.entries = nil }
