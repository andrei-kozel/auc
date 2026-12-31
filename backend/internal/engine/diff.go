package engine

import (
	"reflect"
	"slices"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
)

// maxOps is the op count above which an event is sent as one `reset` (m1-design §6.4).
const maxOps = 500

// differ turns each applied event into ops by comparing the state with a cached copy of what
// every client holds (lot order, lot headers, bid id lists, meta, timer, spin). It has no
// knowledge of event types (rule R4): lot additions, removals and header changes come from
// the caches; touches only tell it which bid records may have changed in place.
// Owned by one actor goroutine.
type differ struct {
	v       *view
	order   []string                 // lot ids as the client orders them
	headers map[string]dto.LotHeader // as the client has them
	lotBids map[string][]string      // bid ids per lot, as the client has them
	pending []string                 // pending bid ids, as the client has them
	meta    dto.AuctionMeta
	timer   dto.Timer
	// The auction wheel's latest spin as the client has it: which spin, and its current
	// flag. The spin itself is sent once (op spin); afterwards only current flips.
	spinID      string
	spinSeq     int64
	spinCurrent bool
	hasSpin     bool
	// The wheel game, the next seal and the lots off the wheel as the client has them. A new
	// game is sent whole; a round only moves it on.
	gameID      string
	gameRound   int
	gameOut     int
	gameCurrent bool
	sealID      string
	wheelOut    []string

	// fallbacks counts events sent as a reset because the generic diff could not express
	// them (e.g. bids reordered inside a list); exposed for tests.
	fallbacks int
}

func newDiffer(v *view, s *auction.Auction) *differ {
	d := &differ{v: v}
	d.resetTo(s)
	return d
}

// resetTo makes the caches match s (after a load or a reset op).
func (d *differ) resetTo(s *auction.Auction) {
	eff := auction.Effective(s.Lots)
	d.order = make([]string, len(s.Lots))
	d.headers = make(map[string]dto.LotHeader, len(s.Lots))
	d.lotBids = make(map[string][]string, len(s.Lots))
	for i, l := range s.Lots {
		d.order[i] = l.ID
		d.headers[l.ID] = dto.NewLotHeader(l, eff[i])
		d.lotBids[l.ID] = bidIDs(l.Bids)
	}
	d.pending = bidIDs(s.Pending)
	d.meta = meta(s)
	d.timer = timerDTO(s.Timer)
	d.hasSpin = s.Spin != nil
	if d.hasSpin {
		d.spinID, d.spinSeq, d.spinCurrent = s.Spin.ID, s.Spin.Seq, auction.SpinCurrentIn(s, eff)
	}
	d.rememberWheel(s, auction.GameCurrentIn(s, eff))
}

func (d *differ) rememberWheel(s *auction.Auction, current bool) {
	d.gameID, d.gameRound, d.gameOut, d.gameCurrent = "", 0, 0, false
	if g := s.Game; g != nil {
		d.gameID, d.gameRound, d.gameOut, d.gameCurrent = g.ID, g.Round, len(g.Out), current
	}
	d.sealID = ""
	if s.Seal != nil {
		d.sealID = s.Seal.ID
	}
	d.wheelOut = s.WheelOut // replaced, never changed in place
}

// wheelOps are the ops of the game, the seal and the lots off the wheel.
func (d *differ) wheelOps(s *auction.Auction, eff []int64) []dto.Op {
	var ops []dto.Op
	current := auction.GameCurrentIn(s, eff)
	switch g := s.Game; {
	case g == nil:
		if d.gameID != "" {
			ops = append(ops, dto.Op{Op: dto.OpGame}) // game absent: null
		}
	case g.ID != d.gameID || g.Round != d.gameRound && g.Round != d.gameRound+1:
		ops = append(ops, dto.Op{Op: dto.OpGame, Game: dto.NewWheelGame(g, current)})
	default:
		if g.Round != d.gameRound {
			ops = append(ops, dto.Op{Op: dto.OpGameRound, Round: dto.NewWheelRound(g, d.gameOut)})
		}
		if current != d.gameCurrent {
			ops = append(ops, dto.Op{Op: dto.OpGameCurrent, Current: &current})
		}
	}
	if s.Seal != nil && s.Seal.ID != d.sealID {
		ops = append(ops, dto.Op{Op: dto.OpSeal, Seal: dto.NewSeal(s.Seal, false)})
	}
	if !slices.Equal(s.WheelOut, d.wheelOut) {
		ops = append(ops, dto.Op{Op: dto.OpWheelOut, LotIDs: s.WheelOut})
	}
	d.rememberWheel(s, current)
	return ops
}

// touchedBids returns the records of the bids an event touches, found in s.
func touchedBids(s *auction.Auction, touches []auction.EntityRef) map[string]auction.Bid {
	want := map[string]bool{}
	for _, r := range touches {
		if r.Kind == auction.EntityBid {
			want[r.ID] = true
		}
	}
	out := make(map[string]auction.Bid, len(want))
	if len(want) == 0 {
		return out
	}
	look := func(bids []auction.Bid) bool {
		for _, b := range bids {
			if want[b.ID] {
				out[b.ID] = b
				if len(out) == len(want) {
					return true
				}
			}
		}
		return false
	}
	if look(s.Pending) {
		return out
	}
	for _, l := range s.Lots {
		if look(l.Bids) {
			return out
		}
	}
	return out
}

// apply applies e to s in place and returns the ops that bring a client from the state
// before to the state after. On an Apply error s may be partly changed.
func (d *differ) apply(s *auction.Auction, e auction.Event) ([]dto.Op, error) {
	touches := e.Touches()
	before := touchedBids(s, touches)
	if err := s.ApplyInPlace(e); err != nil {
		return nil, err
	}
	after := touchedBids(s, touches)
	ops, ok := d.ops(s, touches, before, after) // updates the caches when ok
	if !ok || len(ops) > maxOps {
		if !ok {
			d.fallbacks++
		}
		st := d.v.state(s)
		ops = []dto.Op{{Op: dto.OpReset, State: &st}}
		d.resetTo(s)
	}
	return ops, nil
}

// ops computes the op list; ok=false means the generic diff cannot express the change.
func (d *differ) ops(s *auction.Auction, touches []auction.EntityRef, before, after map[string]auction.Bid) ([]dto.Op, bool) {
	var ops []dto.Op

	m := meta(s)
	if !reflect.DeepEqual(m, d.meta) {
		ops = append(ops, dto.Op{Op: dto.OpAuction, Auction: &m})
	}
	t := timerDTO(s.Timer)
	if t != d.timer {
		ops = append(ops, dto.Op{Op: dto.OpTimer, Timer: &t})
	}

	afterIdx := make(map[string]int, len(s.Lots))
	for i, l := range s.Lots {
		afterIdx[l.ID] = i
	}
	existed := make(map[string]bool, len(d.order))
	clientOrder := make([]string, 0, len(d.order))
	for _, id := range d.order {
		existed[id] = true
		if _, ok := afterIdx[id]; ok {
			clientOrder = append(clientOrder, id)
		} else {
			ops = append(ops, dto.Op{Op: dto.OpLotRemove, LotID: id})
		}
	}

	touchedLots := map[string]bool{}
	for _, r := range touches {
		if r.Kind == auction.EntityLot {
			touchedLots[r.ID] = true
		}
	}

	// Lists whose bids may have changed: touched lots, lots whose count or total moved,
	// and the pending queue when a touched bid was or is there or its length changed.
	type list struct {
		where  string // lot id or dto.WherePending
		before []string
		after  []auction.Bid
	}
	var lists []list
	inPending := func(id string) bool { return slices.Contains(d.pending, id) }
	for _, l := range s.Lots {
		if !existed[l.ID] {
			continue
		}
		cached := d.lotBids[l.ID]
		if touchedLots[l.ID] || len(cached) != len(l.Bids) || d.headers[l.ID].Total != l.Total {
			lists = append(lists, list{where: l.ID, before: cached, after: l.Bids})
		}
	}
	pendingTouched := len(d.pending) != len(s.Pending)
	for id := range before {
		pendingTouched = pendingTouched || inPending(id)
	}
	for _, r := range touches {
		if r.Kind == auction.EntityBid && !pendingTouched {
			pendingTouched = slices.ContainsFunc(s.Pending, func(b auction.Bid) bool { return b.ID == r.ID })
		}
	}
	if pendingTouched {
		lists = append(lists, list{where: dto.WherePending, before: d.pending, after: s.Pending})
	}

	// bid.remove for every bid that left a surviving list or changed in place.
	removed := map[string]bool{}
	var adds [][]dto.Op
	added := map[string]bool{} // queued bids sent whole, with their check
	for _, li := range lists {
		afterSet := make(map[string]bool, len(li.after))
		for _, b := range li.after {
			afterSet[b.ID] = true
		}
		changed := func(id string) bool {
			b, okB := before[id]
			a, okA := after[id]
			return okB && okA && !reflect.DeepEqual(a, b)
		}
		kept := make([]string, 0, len(li.before))
		for _, id := range li.before {
			if !afterSet[id] || changed(id) {
				if !removed[id] {
					removed[id] = true
					ops = append(ops, dto.Op{Op: dto.OpBidRemove, BidID: id})
				}
				continue
			}
			kept = append(kept, id)
		}
		keptSet := make(map[string]bool, len(kept))
		for _, id := range kept {
			keptSet[id] = true
		}
		// bid.add for every bid that entered, ascending final index; simulate the client.
		sim := kept
		var listAdds []dto.Op
		for i, b := range li.after {
			if keptSet[b.ID] {
				continue
			}
			idx := i
			bid := d.v.bid(b)
			if li.where == dto.WherePending {
				bid = d.v.queuedBid(s, b)
				added[b.ID] = true
			}
			listAdds = append(listAdds, dto.Op{Op: dto.OpBidAdd, Where: li.where, Index: &idx, Bid: &bid})
			sim = slices.Insert(sim, min(idx, len(sim)), b.ID)
		}
		if !slices.Equal(sim, bidIDs(li.after)) {
			return nil, false // retained bids changed their relative order
		}
		adds = append(adds, listAdds)
	}

	// lot.add for new lots, ascending index, with their bids.
	eff := auction.Effective(s.Lots)
	for i, l := range s.Lots {
		if existed[l.ID] {
			continue
		}
		lot := dto.NewLot(l, eff[i], d.v.privileged())
		idx := i
		ops = append(ops, dto.Op{Op: dto.OpLotAdd, Lot: &lot, Index: &idx})
		clientOrder = slices.Insert(clientOrder, min(idx, len(clientOrder)), l.ID)
		d.headers[l.ID] = lot.LotHeader
		d.lotBids[l.ID] = bidIDs(l.Bids)
	}
	for _, a := range adds {
		ops = append(ops, a...)
	}

	// bid.check for queued bids whose AI check changed and that were not sent whole.
	for _, r := range touches {
		if r.Kind != auction.EntityCheck {
			continue
		}
		for _, b := range s.Pending {
			if b.InboxID == r.ID && !added[b.ID] {
				ops = append(ops, dto.Op{Op: dto.OpBidCheck, BidID: b.ID, Check: dto.NewBidCheck(checkOf(s, b))})
			}
		}
	}

	// lot.update for surviving lots whose header changed (incl. effective of untouched lots).
	for i, l := range s.Lots {
		if !existed[l.ID] {
			continue
		}
		if cached := d.headers[l.ID]; !headerMatches(cached, l, eff[i]) {
			h := dto.NewLotHeader(l, eff[i])
			ops = append(ops, dto.Op{Op: dto.OpLotUpdate, Header: &h})
			d.headers[l.ID] = h
		}
	}

	ids := lotIDs(s.Lots)
	if !slices.Equal(clientOrder, ids) {
		ops = append(ops, dto.Op{Op: dto.OpLotOrder, LotIDs: ids})
	}

	ops = append(ops, d.wheelOps(s, eff)...)

	// spin last: the whole spin only when a new one was drawn; otherwise only its current
	// flag, which any event may flip (an amount change makes the spin stale; an undo can make
	// it current again). Nothing is built or allocated when nothing changed.
	switch {
	case s.Spin == nil:
		if d.hasSpin {
			ops = append(ops, dto.Op{Op: dto.OpSpin}) // spin absent: null
			d.hasSpin = false
		}
	case !d.hasSpin || s.Spin.ID != d.spinID || s.Spin.Seq != d.spinSeq:
		sp := spinDTO(s, eff)
		ops = append(ops, dto.Op{Op: dto.OpSpin, Spin: sp})
		d.hasSpin, d.spinID, d.spinSeq, d.spinCurrent = true, sp.ID, sp.Seq, sp.Current
	default:
		if cur := auction.SpinCurrentIn(s, eff); cur != d.spinCurrent {
			ops = append(ops, dto.Op{Op: dto.OpSpinCurrent, Current: &cur})
			d.spinCurrent = cur
		}
	}

	// The caches now hold what the client holds after these ops.
	for _, id := range d.order {
		if _, ok := afterIdx[id]; !ok {
			delete(d.headers, id)
			delete(d.lotBids, id)
		}
	}
	for _, li := range lists {
		if li.where == dto.WherePending {
			d.pending = bidIDs(li.after)
		} else {
			d.lotBids[li.where] = bidIDs(li.after)
		}
	}
	d.order, d.meta, d.timer = ids, m, t
	return ops, true
}

// headerMatches reports whether h still describes l without building a new header.
func headerMatches(h dto.LotHeader, l auction.Lot, effective int64) bool {
	if h.ID != l.ID || h.Number != l.Number || h.Name != l.Name || h.Type != l.Type ||
		h.Exclusive != l.Exclusive || h.Pinned != l.Pinned || h.Total != l.Total || h.Effective != effective {
		return false
	}
	if (h.LockedBP == nil) != (l.LockedBP == nil) || (h.LockedBP != nil && *h.LockedBP != *l.LockedBP) {
		return false
	}
	if len(h.Links) != len(l.Links) {
		return false
	}
	for i, k := range l.Links {
		if h.Links[i].Kind != string(k.Kind) || h.Links[i].URL != k.URL {
			return false
		}
	}
	return true
}

func bidIDs(bids []auction.Bid) []string {
	out := make([]string, len(bids))
	for i, b := range bids {
		out[i] = b.ID
	}
	return out
}

func lotIDs(lots []auction.Lot) []string {
	out := make([]string, len(lots))
	for i, l := range lots {
		out[i] = l.ID
	}
	return out
}

// liveEvent wraps ops into the event DTO.
func liveEvent(e auction.Event, ops []dto.Op) dto.LiveEvent {
	if ops == nil {
		ops = []dto.Op{}
	}
	return dto.LiveEvent{
		Seq: e.Seq, Type: string(e.Type), At: e.At,
		Actor:     dto.EventActor{Kind: string(e.Actor.Kind), ID: e.Actor.ID},
		Causation: e.Causation, Ops: ops,
	}
}
