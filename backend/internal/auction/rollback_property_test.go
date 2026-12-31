package auction

import (
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"iter"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
)

// Rollback property and fuzz tests (m4-design §10.1). The random command generator is
// extended with paid arrivals (receiveBid, as the inbox delivers them), refunds, Twitch-side
// cancellations, undo of random events with their dependents and earlier rollbacks; paid
// removals with both choices come from the base generator. Without integration, no paid bid
// exists, so the exact-equality branch (property 3) runs on every seed.

func eventsOf(log []Event) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		for _, e := range log {
			if !yield(e, nil) {
				return
			}
		}
	}
}

// rollbackNow returns a generator hook that rolls back to a random earlier event about once
// in every n commands, as the streamer, with the current seq as the seen seq.
func (g *generator) rollbackNow(n int) func() (Actor, Command, bool) {
	return func() (Actor, Command, bool) {
		s := g.h.state
		if s.Seq < 2 || g.rng.IntN(n) != 0 {
			return Actor{}, nil, false
		}
		return streamer, Rollback{ToSeq: 1 + g.rng.Int64N(s.Seq-1), SeenSeq: s.Seq}, true
	}
}

// rollbackScript drives a generator through one random script: base commands, and with
// integration paid arrivals, refunds and cancellations; plus undos and rollbacks.
type rollbackScript struct {
	g           *generator
	integration bool
	arrivals    int
}

func newRollbackScript(t testing.TB, rng *rand.Rand, integration bool) *rollbackScript {
	g := newGenerator(t, 0)
	g.rng = rng
	g.h.ent = Entitlements{MaxBids: 80, MaxLots: 14}
	g.extra = g.rollbackNow(30)
	return &rollbackScript{g: g, integration: integration}
}

var twitchActor = Actor{Kind: ActorIntegration, ID: "conn-1"}

// step runs one random action; refused ones leave the state alone (checked by the harness's
// callers in other tests; here the properties are checked on the result).
func (sc *rollbackScript) step() {
	g, h, r := sc.g, sc.g.h, sc.g.rng
	if h.state.Status != StatusLive {
		return
	}
	if sc.integration {
		switch r.IntN(14) {
		case 0, 1:
			sc.arrivals++
			id := fmt.Sprintf("inbox-%03d", sc.arrivals)
			h.intake = IntakeRules{AutoAdd: []AutoAdd{AutoAddNever, AutoAddWhenMatches, AutoAddAlways}[r.IntN(3)], AI: AIIntake{On: r.IntN(2) == 0}}
			msg := ""
			if lot, ok := g.pickLot(); ok && r.IntN(2) == 0 {
				msg = lot.Name
			} else if r.IntN(2) == 0 {
				msg = fmt.Sprint("game ", r.IntN(20))
			}
			in := IncomingBid{InboxID: id, ParticipantID: fmt.Sprint("p-viewer-", r.IntN(4)), Source: SourceTwitch,
				ExternalID: "red-" + id, Amount: int64(1 + r.IntN(900)), ReceivedAt: h.now, Message: msg}
			_, _ = h.try(twitchActor, ReceiveBidCommand(in))
			return
		case 2:
			if k, ok := sc.pickRedemption(); ok {
				_, _ = h.try(twitchActor, CanceledOnTwitchCommand(k))
				return
			}
		case 3:
			if k, ok := sc.pickRedemption(); ok {
				_, _ = h.try(streamer, RefundCommand([]string{k}))
				return
			}
		case 4:
			g.maybePlacePaid()
		case 5:
			// A split redemption canceled on Twitch while a manual correction holds one of its
			// parts up: the part stays (m3-design §6.5), so the redemption is partly removed.
			if lotID, b, ok := sc.pickSplitPart(); ok {
				_, _ = h.try(streamer, SetLotAmount{LotID: lotID, Amount: int64(r.IntN(int(b.Amount)))})
				_, _ = h.try(twitchActor, CanceledOnTwitchCommand(b.InboxID))
				return
			}
		}
	}
	if r.IntN(12) == 0 && len(h.log) > 1 {
		target := h.log[r.IntN(len(h.log))]
		if target.Causation == 0 {
			group := append([]int64{target.Seq}, dependents(h.log, []int64{target.Seq})...)
			_, _ = h.undo(streamer, group...)
			return
		}
	}
	actor, cmd := g.command()
	_, _ = h.try(actor, cmd)
}

// pickRedemption returns the inbox id of a random paid record in the state.
func (sc *rollbackScript) pickRedemption() (string, bool) {
	var keys []string
	for _, list := range append(lotBidLists(sc.g.h.state.Lots), sc.g.h.state.Pending) {
		for _, b := range list {
			if b.InboxID != "" {
				keys = append(keys, b.InboxID)
			}
		}
	}
	if len(keys) == 0 {
		return "", false
	}
	return keys[sc.g.rng.IntN(len(keys))], true
}

// pickSplitPart returns a random part, in a lot, of a paid redemption split into several
// records.
func (sc *rollbackScript) pickSplitPart() (string, Bid, bool) {
	s := sc.g.h.state
	count := map[string]int{}
	for _, list := range append(lotBidLists(s.Lots), s.Pending) {
		for _, b := range list {
			if b.InboxID != "" {
				count[b.InboxID]++
			}
		}
	}
	type part struct {
		lotID string
		bid   Bid
	}
	var parts []part
	for _, l := range s.Lots {
		for _, b := range l.Bids {
			if b.InboxID != "" && count[b.InboxID] > 1 {
				parts = append(parts, part{l.ID, b})
			}
		}
	}
	if len(parts) == 0 {
		return "", Bid{}, false
	}
	p := parts[sc.g.rng.IntN(len(parts))]
	return p.lotID, p.bid, true
}

// statesOf replays log and returns the state after every seq (index = seq).
func statesOf(t testing.TB, log []Event) []Auction {
	t.Helper()
	out := make([]Auction, len(log)+1)
	var s Auction
	for _, e := range log {
		if err := s.ApplyInPlace(e); err != nil {
			t.Fatalf("replay seq %d: %v", e.Seq, err)
		}
		out[e.Seq] = s.Clone()
	}
	return out
}

// rollbackOutcome counts what checkRollbackTo saw.
type rollbackOutcome struct {
	applied, noop, exact, refused  int
	requeued, keptRemoved, partial int // carve-outs seen (rules 3, 2 and 4)
}

// checkRollbackTo rolls h back to n on a copy of h and asserts the properties of §10.1:
// 1 Check and touches (applyAll), 2 manual bids and lot headers, 3 exact without paid
// activity after n, 4 P5 and the carve-out lists, 5 timer/spin/numbering, 6 undo restores,
// 7 replay and a second rollback being a no-op (when deep).
func checkRollbackTo(t testing.TB, h *harness, states []Auction, n int64, deep bool, out *rollbackOutcome) {
	t.Helper()
	cur := h.state.Clone()
	target := states[n]
	c := *h
	hc := &c
	hc.state, hc.log = h.state.Clone(), slices.Clone(h.log)
	events, err := hc.try(streamer, Rollback{ToSeq: n, SeenSeq: cur.Seq})
	if err != nil {
		code := CodeOf(err)
		if code != CodeLimit && code != CodeConflict {
			t.Fatalf("rollback to %d: %v", n, err)
		}
		if code == CodeConflict && !hasNegativeLot(t, cur, target, h.log, n) {
			t.Fatalf("rollback to %d refused with %v, but no lot would go negative", n, err)
		}
		out.refused++
		return
	}
	r := hc.state
	paidAfter := slices.ContainsFunc(h.log[n:], func(e Event) bool {
		return e.Type == EventPaidBidsRemoved || (e.Causation == 0 && isPaidArrival(e))
	})

	// 2. Manual bids, lot headers and order, meta.
	if r.Name != target.Name || r.Type != target.Type || r.TypeLabel != target.TypeLabel {
		t.Fatalf("rollback to %d: meta %q/%q, want %q/%q", n, r.Name, r.Type, target.Name, target.Type)
	}
	if !slices.Equal(lotOrder(r.Lots), lotOrder(target.Lots)) {
		t.Fatalf("rollback to %d: lots %v, want %v", n, lotOrder(r.Lots), lotOrder(target.Lots))
	}
	manualOnly := func(bids []Bid) []Bid {
		return slices.DeleteFunc(slices.Clone(bids), func(b Bid) bool { return isPaid(b) })
	}
	for i, l := range r.Lots {
		tl := target.Lots[i]
		hd := func(l Lot) Lot { l.Bids, l.Total = nil, 0; return l }
		if !reflect.DeepEqual(hd(l), hd(tl)) || !reflect.DeepEqual(manualOnly(l.Bids), manualOnly(tl.Bids)) {
			t.Fatalf("rollback to %d: lot %s\n got %+v\nwant %+v", n, l.ID, l, tl)
		}
	}
	if !reflect.DeepEqual(manualOnly(r.Pending), manualOnly(target.Pending)) {
		t.Fatalf("rollback to %d: manual queue bids differ", n)
	}

	// 3. Exact when no paid bid arrived or left after n.
	if !paidAfter {
		out.exact++
		if !reflect.DeepEqual(normalize(r).Lots, normalize(target).Lots) || !reflect.DeepEqual(normalize(r).Pending, normalize(target).Pending) {
			t.Fatalf("rollback to %d without paid activity is not exact\n got %+v\n %+v\nwant %+v\n %+v", n, r.Lots, r.Pending, target.Lots, target.Pending)
		}
	}

	// 4. P5: per redemption, the same points; nothing new; the carve-outs are listed.
	var rb RolledBack
	if len(events) > 0 {
		rb = events[0].Payload.(RolledBack)
	}
	out.partial += checkPaidCarveOuts(t, cur, target, r, rb, h.log, n)
	out.requeued += len(rb.Requeued)
	out.keptRemoved += len(rb.KeptRemoved)

	// 5. Timer, spin and lot numbering are never rolled back.
	if !r.Timer.Equal(cur.Timer) || !reflect.DeepEqual(r.Spin, cur.Spin) || r.NextLotNumber != cur.NextLotNumber || r.Status != cur.Status {
		t.Fatalf("rollback to %d changed the timer, spin, numbering or status", n)
	}

	if len(events) == 0 {
		out.noop++
		normCur := normalize(cur)
		if !reflect.DeepEqual(normalize(r), normCur) {
			t.Fatalf("rollback to %d produced no events but the result differs from the state", n)
		}
		return
	}
	out.applied++
	if len(events) != 1 || events[0].Type != EventRolledBack {
		t.Fatalf("rollback to %d: %v, want one RolledBack", n, eventTypes(events))
	}
	if rb.ToSeq != n || rb.FromSeq != cur.Seq {
		t.Fatalf("rollback to %d: toSeq %d fromSeq %d", n, rb.ToSeq, rb.FromSeq)
	}

	// 7. Replay of the whole log (JSON) reaches R; a second rollback to n changes nothing.
	if deep {
		replayEquals(t, hc)
		again, err := hc.try(streamer, Rollback{ToSeq: n, SeenSeq: hc.state.Seq})
		if err != nil || len(again) != 0 {
			t.Fatalf("second rollback to %d: %v, %v; want no events", n, eventTypes(again), err)
		}
	}

	// 6. Undo of the rollback right after it gives back the state before it.
	if _, err := hc.undo(streamer, events[0].Seq); err != nil {
		t.Fatalf("undo of the rollback to %d: %v", n, err)
	}
	got, want := hc.state.Clone(), cur.Clone()
	got.Seq, want.Seq = 0, 0
	endChecks(want.Checks, got.Checks)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("undo of the rollback to %d did not restore the state\n got %+v\nwant %+v", n, got, want)
	}
}

// hasNegativeLot reports whether some lot of the result would be below zero: the paid
// records that leave (rule 2 and 4) take a target lot below its manual corrections.
func hasNegativeLot(t testing.TB, cur, target Auction, log []Event, n int64) bool {
	t.Helper()
	arrivals := map[string]Bid{}
	for _, e := range log[n:] {
		observeArrival(arrivals, e)
	}
	res, err := buildRollback(&cur, target, arrivals)
	if err != nil {
		t.Fatalf("buildRollback: %v", err)
	}
	return res.negativeLot != 0
}

// checkPaidCarveOuts asserts P5 and the rules of §4.5 per redemption key.
// It returns how many redemptions were partly removed (rule 4).
func checkPaidCarveOuts(t testing.TB, cur, target, r Auction, rb RolledBack, log []Event, n int64) (partial int) {
	t.Helper()
	recs := func(s Auction) map[string]map[string]string { // key → bid id → place
		out := map[string]map[string]string{}
		for _, l := range s.Lots {
			for _, b := range l.Bids {
				if isPaid(b) {
					k := redemptionKey(b)
					if out[k] == nil {
						out[k] = map[string]string{}
					}
					out[k][b.ID] = l.ID
				}
			}
		}
		for _, b := range s.Pending {
			if isPaid(b) {
				k := redemptionKey(b)
				if out[k] == nil {
					out[k] = map[string]string{}
				}
				out[k][b.ID] = pendingWhere
			}
		}
		return out
	}
	pt, pr := recs(target), recs(r)
	keysOf := func(s Auction) map[string]int64 {
		out := map[string]int64{}
		for _, list := range append(lotBidLists(s.Lots), s.Pending) {
			for _, b := range list {
				if isPaid(b) {
					out[redemptionKey(b)] += b.Amount
				}
			}
		}
		return out
	}
	sumC, sumT, sumR := keysOf(cur), keysOf(target), keysOf(r)
	for k, v := range sumR {
		if sumC[k] != v {
			t.Fatalf("rollback to %d: redemption %s holds %d points, %d before (P5)", n, k, v, sumC[k])
		}
	}
	for k, v := range sumC {
		if sumR[k] != v {
			t.Fatalf("rollback to %d: redemption %s lost points: %d → %d (P5)", n, k, v, sumR[k])
		}
	}
	arrivals := map[string]Bid{}
	for _, e := range log[n:] {
		observeArrival(arrivals, e)
	}
	requeued, kept := toSet(rb.Requeued), toSet(rb.KeptRemoved)
	wantRequeued, wantKept := map[string]bool{}, map[string]bool{}
	listed := rb.FromSeq != 0 // a no-op rollback has no event, so no lists
	for k := range union(sumC, sumT) {
		_, inT := sumT[k]
		_, inC := sumC[k]
		arr, arrived := arrivals[k]
		switch {
		case inT && sumC[k] == sumT[k]: // 1. exact, at the target's places
			if !reflect.DeepEqual(pr[k], pt[k]) {
				t.Fatalf("rollback to %d: redemption %s should be exactly as at %d: %v, want %v", n, k, n, pr[k], pt[k])
			}
		case !inC: // 2. removed since: stays removed
			if len(pr[k]) != 0 {
				t.Fatalf("rollback to %d: removed redemption %s: %v", n, k, pr[k])
			}
			if inT {
				wantKept[k] = true
			}
		case !inT && arrived && sumC[k] == arr.Amount: // 3. arrived since: the arrival record, queued
			want := map[string]string{arr.ID: pendingWhere}
			if !reflect.DeepEqual(pr[k], want) {
				t.Fatalf("rollback to %d: arrived redemption %s: %v, want %v", n, k, pr[k], want)
			}
			i := r.PendingIndex(arr.ID)
			if !bidEqual(r.Pending[i], arr) {
				t.Fatalf("rollback to %d: requeued %+v, want the arrival %+v", n, r.Pending[i], arr)
			}
			wantRequeued[k] = true
		default: // 4. partly removed: what is left, at its target place or queued
			partial++
			queued := false
			for id, where := range pr[k] {
				if tw, ok := pt[k][id]; ok && tw != where {
					t.Fatalf("rollback to %d: partial %s record %s at %s, want %s", n, k, id, where, tw)
				} else if !ok && where != pendingWhere {
					t.Fatalf("rollback to %d: partial %s record %s at %s, want the queue", n, k, id, where)
				} else if !ok {
					queued = true
				}
			}
			if queued {
				wantRequeued[k] = true
			}
			if inT || arrived {
				wantKept[k] = true
			}
		}
	}
	if listed {
		if len(rb.Requeued) != len(requeued) || !reflect.DeepEqual(requeued, wantRequeued) {
			t.Fatalf("rollback to %d: Requeued = %v, want %v", n, rb.Requeued, wantRequeued)
		}
		if len(rb.KeptRemoved) != len(kept) || !reflect.DeepEqual(kept, wantKept) {
			t.Fatalf("rollback to %d: KeptRemoved = %v, want %v", n, rb.KeptRemoved, wantKept)
		}
	}
	return partial
}

func TestPropertyRollback(t *testing.T) {
	var total rollbackOutcome
	results := make([]rollbackOutcome, 200)
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(200) {
			t.Run(fmt.Sprint("seed-", seed), func(t *testing.T) {
				t.Parallel()
				rng := rand.New(rand.NewPCG(seed, 0x0110))
				// Odd seeds have no integration: no paid bids, so every rollback must be exact.
				sc := newRollbackScript(t, rng, seed%2 == 0)
				steps := 100 + rng.IntN(300)
				for range steps {
					sc.step()
				}
				h := sc.g.h
				if h.state.Status != StatusLive || h.state.Seq < 3 {
					return
				}
				states := statesOf(t, h.log)
				ns := []int64{1, h.state.Seq - 1}
				for range 20 {
					ns = append(ns, 1+rng.Int64N(h.state.Seq-1))
				}
				var out rollbackOutcome
				for i, n := range ns {
					checkRollbackTo(t, h, states, n, i < 4, &out)
				}
				if !sc.integration && out.exact+out.refused != len(ns) {
					t.Fatalf("without integration %d of %d rollbacks were exact (%d refused)", out.exact, len(ns), out.refused)
				}
				results[seed] = out
			})
		}
	})
	for _, r := range results {
		total.applied += r.applied
		total.noop += r.noop
		total.exact += r.exact
		total.refused += r.refused
		total.requeued += r.requeued
		total.keptRemoved += r.keptRemoved
		total.partial += r.partial
	}
	t.Logf("rollbacks: %+v", total)
	if total.applied == 0 || total.noop == 0 || total.exact == 0 || total.refused == 0 ||
		total.requeued == 0 || total.keptRemoved == 0 || total.partial == 0 {
		t.Fatalf("the random runs never reached every outcome: %+v; widen the generator", total)
	}
}

// byteSource drives math/rand from the fuzz input: its bytes first, then a PCG seeded from
// them, so a short input still yields a whole script and every byte changes it.
type byteSource struct {
	data []byte
	tail *rand.PCG
}

func newByteSource(data []byte) *byteSource {
	h := fnv.New64a()
	_, _ = h.Write(data)
	return &byteSource{data: data, tail: rand.NewPCG(h.Sum64(), uint64(len(data)))}
}

func (b *byteSource) Uint64() uint64 {
	if len(b.data) == 0 {
		return b.tail.Uint64()
	}
	var buf [8]byte
	n := copy(buf[:], b.data)
	b.data = b.data[n:]
	return binary.LittleEndian.Uint64(buf[:])
}

// FuzzRollback decodes the fuzz bytes into a command script (the property test's generator
// driven by the bytes) and asserts properties 1, 3, 4 and 6 for a few rollback targets.
func FuzzRollback(f *testing.F) {
	for _, seed := range []uint64{0, 1, 2, 3, 7, 42, 1234} {
		var b [8]byte
		binary.LittleEndian.PutUint64(b[:], seed)
		f.Add(b[:])
	}
	f.Add([]byte{})
	f.Add([]byte("rollback to before the merge"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 4096 {
			return
		}
		rng := rand.New(newByteSource(data))
		integration := len(data) == 0 || data[0]%2 == 0
		sc := newRollbackScript(t, rng, integration)
		for range 60 + rng.IntN(120) {
			sc.step()
		}
		h := sc.g.h
		if h.state.Status != StatusLive || h.state.Seq < 3 {
			return
		}
		states := statesOf(t, h.log)
		var out rollbackOutcome
		for i := range 4 {
			checkRollbackTo(t, h, states, 1+rng.Int64N(h.state.Seq-1), i == 0, &out)
		}
	})
}
