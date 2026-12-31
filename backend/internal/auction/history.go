package auction

import (
	"cmp"
	"fmt"
	"iter"
	"maps"
	"slices"
)

// Rollback needs the auction's state at an earlier seq, which only the stored log can give.
// The engine reads it outside the actor and binds it into the command, like participants
// (ParticipantRefs/BindParticipants): HistoryNeeded says which seq, PrepareRollback computes
// the input from a snapshot and the events after it, BindHistory puts it into the command
// (m4-design §4.5, §6.4).

// RollbackInput is what a rollback to ToSeq needs from the log, computed by PrepareRollback.
type RollbackInput struct {
	ToSeq   int64 // the seq rolled back to; Target.Seq == ToSeq
	UpToSeq int64 // the last event read; DecideCommand reads (UpToSeq, state.Seq] from ctx.Log
	Target  Auction
	// Arrivals: redemption key (inbox id) → the record its arrival brought in, for paid bids
	// that arrived in (ToSeq, UpToSeq].
	Arrivals map[string]Bid
}

// HistoryNeeded reports whether cmd needs the state at an earlier seq, and which: only
// rollback does. A rollback to a seq below 1 needs nothing; DecideCommand refuses it.
func HistoryNeeded(cmd Command) (toSeq int64, ok bool) {
	if c, ok := cmd.(Rollback); ok && c.ToSeq >= 1 {
		return c.ToSeq, true
	}
	return 0, false
}

// BindHistory returns cmd with in bound, for a command HistoryNeeded asked for; any other
// command is returned unchanged.
func BindHistory(cmd Command, in RollbackInput) Command {
	if c, ok := cmd.(Rollback); ok {
		c.in = &in
		return c
	}
	return cmd
}

// PrepareRollback replays from start (a snapshot at or before toSeq, or the zero state) to
// toSeq, then reads the events after toSeq up to the last one yielded, collecting Arrivals.
// The events must follow start without a gap. Pure.
func PrepareRollback(start Auction, toSeq int64, events iter.Seq2[Event, error]) (RollbackInput, error) {
	if toSeq < 1 {
		return RollbackInput{}, errorf(CodeInvalid, "rollback needs toSeq ≥ 1")
	}
	if start.Seq > toSeq {
		return RollbackInput{}, errorf(CodeInvalid, "the start state (seq %d) is after toSeq %d", start.Seq, toSeq)
	}
	s := start.Clone()
	in := RollbackInput{ToSeq: toSeq, Arrivals: map[string]Bid{}}
	last := s.Seq
	for e, err := range events {
		if err != nil {
			return RollbackInput{}, err
		}
		if e.Seq != last+1 {
			return RollbackInput{}, errorf(CodeInvalid, "log seq %d follows %d", e.Seq, last)
		}
		last = e.Seq
		if e.Seq <= toSeq {
			if err := s.ApplyInPlace(e); err != nil {
				return RollbackInput{}, err
			}
			continue
		}
		observeArrival(in.Arrivals, e)
	}
	if s.Seq != toSeq {
		return RollbackInput{}, errorf(CodeInvalid, "the log ends at seq %d, before %d", s.Seq, toSeq)
	}
	in.Target, in.UpToSeq = s, last
	return in, nil
}

// observeArrival records the paid bid e brought in from outside (a paid BidQueued or
// BidPlaced that no undo produced), keyed by its redemption; the first arrival wins.
func observeArrival(into map[string]Bid, e Event) {
	if e.Causation != 0 {
		return
	}
	var b Bid
	switch p := e.Payload.(type) {
	case BidQueued:
		b = p.Bid
	case BidPlaced:
		b = p.Bid
	default:
		return
	}
	if !isPaid(b) {
		return
	}
	k := redemptionKey(b)
	if _, seen := into[k]; seen {
		return
	}
	b = cloneBid(b)
	b.PlacedBy = ""
	into[k] = b
}

// decideRollback decides a rollback (m4-design §4.5). decide has checked that the auction is
// live and that the actor holds Roll back and Undo others.
func decideRollback(s *Auction, c Rollback, ctx DecideContext) ([]Payload, error) {
	if err := checkRollbackInput(s, c.ToSeq, c.in); err != nil {
		return nil, err
	}
	if c.SeenSeq < c.ToSeq || c.SeenSeq > s.Seq {
		return nil, errorf(CodeInvalid, "seenSeq must be %d..%d", c.ToSeq, s.Seq)
	}
	arrivals, err := arrivalsAfter(s, *c.in, ctx.Log)
	if err != nil {
		return nil, err
	}
	// PD-4: refused if a person acted since the preview; integrations and the system (Twitch
	// bids, the timer) are tolerated.
	if c.SeenSeq < s.Seq {
		gap, ok := logAfter(ctx.Log, c.SeenSeq, s.Seq)
		if !ok {
			return nil, errorf(CodeConflict, "the events since the preview are not in memory; preview again")
		}
		for _, e := range gap {
			if isHuman(e.Actor) {
				return nil, &Error{Code: CodeConflict, Seq: e.Seq,
					Msg: fmt.Sprintf("someone acted after the preview (event %d); preview again", e.Seq)}
			}
		}
	}
	res, err := buildRollback(s, c.in.Target, arrivals)
	if err != nil {
		return nil, err
	}
	if err := res.refusal(s, ctx.Entitlements); err != nil {
		return nil, err
	}
	if res.noop() {
		return nil, nil
	}
	return []Payload{res.event}, nil
}

func isHuman(a Actor) bool { return a.Kind == ActorStreamer || a.Kind == ActorModerator }

// checkRollbackInput validates the bound input against s.
func checkRollbackInput(s *Auction, toSeq int64, in *RollbackInput) error {
	switch {
	case in == nil:
		return errorf(CodeInvalid, "rollback has no history bound")
	case toSeq < 1 || toSeq >= s.Seq:
		return errorf(CodeInvalid, "toSeq must be 1..%d", s.Seq-1)
	case in.ToSeq != toSeq || in.Target.Seq != toSeq:
		return errorf(CodeInvalid, "the bound history is for seq %d, not %d", in.Target.Seq, toSeq)
	case in.UpToSeq < toSeq || in.UpToSeq > s.Seq:
		return errorf(CodeInvalid, "the bound history was read up to seq %d (state at %d)", in.UpToSeq, s.Seq)
	}
	return nil
}

// arrivalsAfter returns the arrivals after in.ToSeq: those in the input and those in the
// tail after in.UpToSeq, which must hold every event up to s.Seq (else conflict: the engine
// prepares again).
func arrivalsAfter(s *Auction, in RollbackInput, log []Event) (map[string]Bid, error) {
	arrivals := make(map[string]Bid, len(in.Arrivals))
	for k, b := range in.Arrivals {
		arrivals[k] = b
	}
	if in.UpToSeq < s.Seq {
		gap, ok := logAfter(log, in.UpToSeq, s.Seq)
		if !ok {
			return nil, errorf(CodeConflict, "events %d..%d are not in memory; try again", in.UpToSeq+1, s.Seq)
		}
		for _, e := range gap {
			observeArrival(arrivals, e)
		}
	}
	return arrivals, nil
}

// logAfter returns the events (after, upTo] of log, or false when log does not hold all of
// them in order.
func logAfter(log []Event, after, upTo int64) ([]Event, bool) {
	i, found := slices.BinarySearchFunc(log, after+1, func(e Event, seq int64) int { return cmp.Compare(e.Seq, seq) })
	if !found {
		return nil, false
	}
	n := int(upTo - after)
	if i+n > len(log) {
		return nil, false
	}
	out := log[i : i+n]
	for j, e := range out {
		if e.Seq != after+1+int64(j) || e.Payload == nil {
			return nil, false
		}
	}
	return out, true
}

// rollbackResult is a computed rollback: the event, the resulting state and whether a lot
// of the result is below zero (its number; 0 = none).
type rollbackResult struct {
	event       RolledBack
	result      Auction
	negativeLot int
}

func (r rollbackResult) noop() bool {
	p := r.event
	return p.Meta == nil && len(p.Removed) == 0 && len(p.Added) == 0 && p.Pending == nil
}

// refusal is what refuses the rollback once computed: a lot below zero (conflict) or a cap,
// which, as for undo, refuses only a result above the cap and above the current count.
func (r rollbackResult) refusal(s *Auction, ent Entitlements) error {
	if r.negativeLot != 0 {
		return errorf(CodeConflict, "rolling back to #%d would make lot #%d negative", r.event.ToSeq, r.negativeLot)
	}
	if limit := ent.maxBids(); r.result.BidCount > limit && r.result.BidCount > s.BidCount {
		return limitError(LimitBids, "rollback would take the auction above its limit of %d bids", limit)
	}
	if limit := ent.maxLots(); len(r.result.Lots) > limit && len(r.result.Lots) > len(s.Lots) {
		return limitError(LimitLots, "rollback would take the auction above its limit of %d lots", limit)
	}
	return nil
}

// Values of RollbackSummary.Blocked.
const (
	RollbackBlockedNegativeLot = "negative_lot"
	RollbackBlockedLimit       = "limit"
)

func (r rollbackResult) blocked(s *Auction, ent Entitlements) string {
	err := r.refusal(s, ent)
	switch {
	case err == nil:
		return ""
	case CodeOf(err) == CodeLimit:
		return RollbackBlockedLimit
	}
	return RollbackBlockedNegativeLot
}

// keyedRecord is a paid record of a redemption in a state: where it is ("" = the queue) and the record.
type keyedRecord struct {
	lotID string
	bid   Bid
}

// paidByKey groups the paid records of s by redemption, lots in table order then the queue.
func paidByKey(s *Auction) (map[string][]keyedRecord, []string) {
	out := map[string][]keyedRecord{}
	var keys []string
	see := func(lotID string, b Bid) {
		if !isPaid(b) {
			return
		}
		k := redemptionKey(b)
		if _, ok := out[k]; !ok {
			keys = append(keys, k)
		}
		out[k] = append(out[k], keyedRecord{lotID: lotID, bid: b})
	}
	for _, l := range s.Lots {
		for _, b := range l.Bids {
			see(l.ID, b)
		}
	}
	for _, b := range s.Pending {
		see("", b)
	}
	return out, keys
}

func recordSum(recs []keyedRecord) int64 {
	var sum int64
	for _, r := range recs {
		sum += r.bid.Amount // ≤ 10,000 × MaxBidAmount: fits
	}
	return sum
}

// buildRollback computes the result R of rolling s back to target (m4-design §4.5) and the
// RolledBack that turns s into R.
func buildRollback(s *Auction, target Auction, arrivals map[string]Bid) (rollbackResult, error) {
	cur, curKeys := paidByKey(s)
	tgt, tgtKeys := paidByKey(&target)

	keepTarget := map[string]bool{} // paid record ids that stay at their place in target
	var appended []Bid              // paid records appended to the queue
	var requeued, keptRemoved []string
	keys := slices.Clone(tgtKeys)
	for _, k := range curKeys {
		if _, ok := tgt[k]; !ok {
			keys = append(keys, k)
		}
	}
	for _, k := range keys {
		rC, rT := cur[k], tgt[k]
		arr, arrived := arrivals[k]
		switch {
		case len(rT) > 0 && recordSum(rC) == recordSum(rT): // 1. exact
			for _, r := range rT {
				keepTarget[r.bid.ID] = true
			}
		case len(rC) == 0: // 2. removed since toSeq: stays removed
			keptRemoved = append(keptRemoved, k)
		case len(rT) == 0 && arrived && recordSum(rC) == arr.Amount: // 3. arrived since: to the queue
			appended = append(appended, cloneBid(arr))
			requeued = append(requeued, k)
		default: // 4. partly removed: what is left, at its place in target or in the queue
			inTarget := map[string]bool{}
			for _, r := range rT {
				inTarget[r.bid.ID] = true
			}
			queued := false
			for _, r := range rC {
				if inTarget[r.bid.ID] {
					keepTarget[r.bid.ID] = true
					continue
				}
				b := cloneBid(r.bid)
				b.PlacedBy = ""
				appended = append(appended, b)
				queued = true
			}
			if queued {
				requeued = append(requeued, k)
			}
			if len(rT) > 0 || arrived {
				keptRemoved = append(keptRemoved, k)
			}
		}
	}
	slices.SortFunc(appended, func(a, b Bid) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	keep := func(b Bid) bool { return !isPaid(b) || keepTarget[b.ID] }

	r := s.Clone()
	r.Name, r.Type, r.TypeLabel = target.Name, target.Type, target.TypeLabel
	r.Lots = make([]Lot, 0, len(target.Lots))
	res := rollbackResult{}
	for _, l := range target.Lots {
		lot := l.clone()
		lot.Bids = slices.DeleteFunc(lot.Bids, func(b Bid) bool { return !keep(b) })
		if lot.Bids == nil {
			lot.Bids = []Bid{}
		}
		total, ok := sumBids(lot.Bids)
		if !ok {
			return res, errorf(CodeConflict, "rolling back would overflow lot #%d", lot.Number)
		}
		lot.Total = total
		r.Lots = append(r.Lots, lot)
		if total < 0 && res.negativeLot == 0 {
			res.negativeLot = lot.Number
		}
	}
	r.Pending = slices.DeleteFunc(cloneBids(target.Pending), func(b Bid) bool { return !keep(b) })
	if r.Pending == nil {
		r.Pending = []Bid{}
	}
	r.Pending = append(r.Pending, appended...)
	count := len(r.Pending)
	for _, l := range r.Lots {
		count += len(l.Bids)
	}
	r.BidCount = count
	r.dropChecks(slices.Collect(maps.Keys(r.Checks))...) // bids typed in since are gone
	if res.negativeLot == 0 {
		if err := Check(r); err != nil {
			// Unreachable: every part comes from a valid state, and paid records only leave.
			return res, errorf(CodeConflict, "rolling back to #%d would break the auction: %v", target.Seq, err)
		}
	}
	res.result = r
	res.event = rollbackDiff(s, &r)
	res.event.ToSeq = target.Seq
	res.event.Requeued, res.event.KeptRemoved = requeued, keptRemoved
	return res, nil
}

// rollbackDiff is the RolledBack that turns s into r: lots that leave or change, lots that
// enter or change, the order, the queue and the meta. A lot that is unchanged but would move
// relative to the other unchanged lots is listed as changed, so the lots in neither list keep
// their relative order (touches).
func rollbackDiff(s, r *Auction) RolledBack {
	curByID := make(map[string]Lot, len(s.Lots))
	for _, l := range s.Lots {
		curByID[l.ID] = l
	}
	same := map[string]bool{}
	pos := map[string]int{} // position in r
	for i, l := range r.Lots {
		pos[l.ID] = i
		if c, ok := curByID[l.ID]; ok && lotEqual(c, l) {
			same[l.ID] = true
		}
	}
	// Unchanged lots in s's order, by their position in r: those off the longest increasing
	// run moved and are listed as changed.
	var seq []string
	for _, l := range s.Lots {
		if same[l.ID] {
			seq = append(seq, l.ID)
		}
	}
	stay := longestIncreasing(seq, func(id string) int { return pos[id] })
	for _, id := range seq {
		if !stay[id] {
			same[id] = false
		}
	}
	p := RolledBack{FromSeq: s.Seq, OrderFrom: lotOrder(s.Lots), Order: lotOrder(r.Lots), Removed: []Lot{}, Added: []Lot{}}
	for _, l := range s.Lots {
		if !same[l.ID] {
			p.Removed = append(p.Removed, l.clone())
		}
	}
	for _, l := range r.Lots {
		if !same[l.ID] {
			p.Added = append(p.Added, l.clone())
		}
	}
	if !bidsEqual(s.Pending, r.Pending) {
		from := cloneBids(s.Pending)
		if from == nil {
			from = []Bid{}
		}
		p.Pending = &PendingChange{From: from, To: cloneBids(r.Pending)}
	}
	if from, to := metaOfAuction(s), metaOfAuction(r); from != to {
		p.Meta = &MetaChange{From: from, To: to}
	}
	for key, c := range s.Checks {
		if _, stays := r.Checks[key]; stays {
			continue
		}
		if p.ChecksRemoved == nil {
			p.ChecksRemoved = map[string]BidCheck{}
		}
		p.ChecksRemoved[key] = c.left()
	}
	return p
}

// longestIncreasing returns the members of a longest subsequence of ids whose keys increase.
func longestIncreasing(ids []string, key func(string) int) map[string]bool {
	var tails []int // index into ids of the smallest tail of a run of length i+1
	prev := make([]int, len(ids))
	for i, id := range ids {
		k := key(id)
		j, _ := slices.BinarySearchFunc(tails, k, func(t, k int) int { return cmp.Compare(key(ids[t]), k) })
		if j > 0 {
			prev[i] = tails[j-1]
		} else {
			prev[i] = -1
		}
		if j == len(tails) {
			tails = append(tails, i)
		} else {
			tails[j] = i
		}
	}
	out := map[string]bool{}
	if len(tails) == 0 {
		return out
	}
	for i := tails[len(tails)-1]; i >= 0; i = prev[i] {
		out[ids[i]] = true
	}
	return out
}

// RollbackSummary is what a rollback to ToSeq would do, for the preview (m4-design §7.2).
type RollbackSummary struct {
	ToSeq              int64
	LotsRestored       int // lots that come back or are created again
	LotsRemoved        int // lots that leave
	LotsChanged        int // lots that stay with other values (or another place)
	ManualBidsRestored int // manual bid records that come back
	ManualBidsRemoved  int // manual bid records that leave
	Requeued           int // redemptions sent to the queue (arrived after ToSeq)
	KeptRemoved        int // redemptions removed after ToSeq that stay removed
	MetaChanged        bool
	QueueChanged       bool // the pending queue changes (including order-only changes)
	// People are the humans (streamer, moderators) who acted after ToSeq, in the order they
	// first appear in log; the HTTP layer joins their names.
	People []Actor
	// Blocked says why the rollback would be refused: RollbackBlockedNegativeLot or
	// RollbackBlockedLimit; "" when it would pass.
	Blocked string
}

// DescribeRollback summarises a rollback of cur to in.ToSeq for the preview. log holds the
// events after in.UpToSeq (the tail; for People also those after ToSeq when available).
func DescribeRollback(cur Auction, in RollbackInput, log []Event, ent Entitlements) (RollbackSummary, error) {
	if cur.Status != StatusLive {
		return RollbackSummary{}, errorf(CodeEnded, "auction %s is %s", cur.ID, cur.Status)
	}
	if err := checkRollbackInput(&cur, in.ToSeq, &in); err != nil {
		return RollbackSummary{}, err
	}
	arrivals, err := arrivalsAfter(&cur, in, log)
	if err != nil {
		return RollbackSummary{}, err
	}
	res, err := buildRollback(&cur, in.Target, arrivals)
	if err != nil {
		return RollbackSummary{}, err
	}
	p := res.event
	sum := RollbackSummary{ToSeq: in.ToSeq, Requeued: len(p.Requeued), KeptRemoved: len(p.KeptRemoved),
		MetaChanged: p.Meta != nil, QueueChanged: p.Pending != nil, Blocked: res.blocked(&cur, ent), People: []Actor{}}
	before := toSet(lotOrder(p.Removed))
	after := toSet(lotOrder(p.Added))
	for id := range after {
		if before[id] {
			sum.LotsChanged++
		} else {
			sum.LotsRestored++
		}
	}
	for id := range before {
		if !after[id] {
			sum.LotsRemoved++
		}
	}
	manual := func(a *Auction) map[string]bool {
		out := map[string]bool{}
		for _, list := range append(lotBidLists(a.Lots), a.Pending) {
			for _, b := range list {
				if !isPaid(b) {
					out[b.ID] = true
				}
			}
		}
		return out
	}
	mc, mr := manual(&cur), manual(&res.result)
	for id := range mr {
		if !mc[id] {
			sum.ManualBidsRestored++
		}
	}
	for id := range mc {
		if !mr[id] {
			sum.ManualBidsRemoved++
		}
	}
	seen := map[Actor]bool{}
	for _, e := range log {
		a := e.Actor.recorded()
		if e.Seq > in.ToSeq && isHuman(a) && !seen[a] {
			seen[a] = true
			sum.People = append(sum.People, a)
		}
	}
	return sum, nil
}
