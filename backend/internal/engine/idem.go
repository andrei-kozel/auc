package engine

import (
	"slices"
	"time"

	"auc/backend/internal/httpapi/dto"
)

// idem remembers command results by (user, clientCmdId) for a TTL, so a retried command
// returns its original result instead of applying twice (ADR-0003 item 7). It is seeded from
// the stored client_cmd_id of the tail on load, so retries stay safe across a restart.
//
// Errors are remembered too, rate_limited and conflict included (m1-design §4.4, by
// design): a clientCmdId names one attempt, and its answer never changes within the TTL.
// Clients send a new id for a new attempt (ours does; M1 review H4.1). A hit is answered
// from the map and not stored again, so its TTL is never extended (H4.2).
// Owned by one actor goroutine; not safe for concurrent use.
type idem struct {
	ttl     time.Duration
	max     int
	entries map[idemKey]idemEntry
	order   []idemKey // insertion order, for expiry
}

type idemKey struct{ userID, cmdID string }

type idemEntry struct {
	result dto.CommandResult
	err    error
	at     time.Time
}

func newIdem(ttl time.Duration, maxEntries int) *idem {
	return &idem{ttl: ttl, max: maxEntries, entries: map[idemKey]idemEntry{}}
}

func (m *idem) get(userID, cmdID string, now time.Time) (idemEntry, bool) {
	if cmdID == "" {
		return idemEntry{}, false
	}
	e, ok := m.entries[idemKey{userID, cmdID}]
	if !ok || now.Sub(e.at) > m.ttl {
		return idemEntry{}, false
	}
	return e, true
}

func (m *idem) put(userID, cmdID string, e idemEntry) {
	if cmdID == "" {
		return
	}
	m.expire(e.at)
	k := idemKey{userID, cmdID}
	if _, ok := m.entries[k]; ok {
		// Still remembered (an id reused after its TTL whose entry was not evicted yet): move
		// it to the end, so order stays chronological and expire stops at the first live
		// entry for the right reason (M3 review L3).
		if i := slices.Index(m.order, k); i >= 0 {
			m.order = slices.Delete(m.order, i, i+1)
		}
	}
	m.order = append(m.order, k)
	m.entries[k] = e
	m.expire(e.at) // trim to max
}

// seed records a committed command found in the log: its events span firstSeq..seq.
func (m *idem) seed(userID, cmdID string, seq int64, at time.Time) {
	k := idemKey{userID, cmdID}
	e, ok := m.entries[k]
	if !ok {
		m.put(userID, cmdID, idemEntry{result: dto.CommandResult{FirstSeq: seq, Seq: seq}, at: at})
		return
	}
	e.result.Seq = max(e.result.Seq, seq)
	e.result.FirstSeq = min(e.result.FirstSeq, seq)
	m.entries[k] = e
}

func (m *idem) expire(now time.Time) {
	drop := 0
	for _, k := range m.order {
		e, ok := m.entries[k]
		if ok && now.Sub(e.at) <= m.ttl && len(m.order)-drop <= m.max {
			break
		}
		delete(m.entries, k)
		drop++
	}
	if drop > 0 {
		n := copy(m.order, m.order[drop:])
		clear(m.order[n:])
		m.order = m.order[:n]
	}
}
