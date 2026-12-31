package engine

import (
	"cmp"
	"reflect"
	"slices"
	"sync"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/moderators"
)

// view turns domain state into privileged DTOs, joining nicknames and messages. It builds
// the full audience's DTOs; the masked audience's are derived from them (stateIn,
// dto.MaskAmounts; m4-design §6.3).
type view struct {
	names map[string]string // participant id → nickname
	// staff holds the participants that are a user's own (manual, `user:<id>`: the streamer
	// or a moderator, m5-design §2.2); only true entries. Keyed like names and pruned with it.
	staff  map[string]bool
	texts  map[string]bidText // by message key
	limits dto.Limits
}

// bidText is a bid's message and the title AI reads in it when the catalogue has none. Both are
// erased together.
type bidText struct {
	message string
	guess   *auction.CheckGuess
}

// apply takes over a text of a decision. An erased message stays gone.
func (v *view) apply(t auction.BidText) {
	if !t.Checked {
		v.texts[t.BidID] = bidText{message: t.Message}
		return
	}
	if cur, ok := v.texts[t.BidID]; ok {
		cur.guess = t.Guess
		v.texts[t.BidID] = cur
	}
}

func (v *view) privileged() dto.PrivilegedView {
	return dto.PrivilegedView{
		ViewAmounts: true,
		Names:       dto.NameMap(v.names),
		Messages:    func(key string) string { return v.texts[key].message },
		Staff:       func(id string) bool { return v.staff[id] },
	}
}

func (v *view) state(s *auction.Auction) dto.AuctionState {
	eff := auction.Effective(s.Lots)
	pv := v.privileged()
	out := dto.AuctionState{
		Seq:      s.Seq,
		Auction:  meta(s),
		Timer:    timerDTO(s.Timer),
		Lots:     make([]dto.Lot, len(s.Lots)),
		Pending:  make([]dto.Bid, len(s.Pending)),
		Limits:   v.limits,
		Spin:     spinDTO(s, eff),
		Game:     dto.NewWheelGame(s.Game, auction.GameCurrentIn(s, eff)),
		Seal:     dto.NewSeal(s.Seal, false),
		WheelOut: append([]string{}, s.WheelOut...),
	}
	for i, l := range s.Lots {
		out.Lots[i] = dto.NewLot(l, eff[i], pv)
	}
	for i, b := range s.Pending {
		out.Pending[i] = dto.NewQueuedBid(b, v.check(s, b), pv)
	}
	return out
}

// stateIn is the state in an audience: amounts masked for audienceMasked.
func (v *view) stateIn(s *auction.Auction, aud audience) dto.AuctionState {
	st := v.state(s)
	if aud == audienceMasked {
		st = dto.MaskState(st)
	}
	return st
}

func (v *view) bid(b auction.Bid) dto.Bid { return dto.NewBid(b, v.privileged()) }

func (v *view) queuedBid(s *auction.Auction, b auction.Bid) dto.Bid {
	return dto.NewQueuedBid(b, v.check(s, b), v.privileged())
}

// check is the AI check of a bid, or nil.
func (v *view) check(s *auction.Auction, b auction.Bid) *dto.BidCheck {
	c, ok := s.Checks[b.CheckKey()]
	if !ok {
		return nil
	}
	return dto.NewBidCheck(&c, v.texts[b.TextKey()].guess)
}

// viewerOf is the AuctionState's viewer for who: their role and permissions as wire names,
// every permission for the streamer. Zero for anyone else (m4-design §6.2).
func viewerOf(who auction.Actor) dto.Viewer {
	switch who.Kind {
	case auction.ActorStreamer:
		return dto.Viewer{Role: dto.RoleStreamer, Permissions: auction.AllPermissions.Names()}
	case auction.ActorModerator:
		return dto.Viewer{Role: dto.RoleModerator, Permissions: who.Permissions.Names()}
	}
	return dto.Viewer{}
}

// teamOf is the team of streamerID's auctions given their active grants (moderators.Store.
// Active, which holds the streamer's own row with their name): the streamer first, then the
// moderators by name, then user id. With no grants (Options.Grants nil) the streamer alone,
// without a name.
func teamOf(streamerID string, grants map[string]moderators.Grant) []dto.TeamMember {
	out := make([]dto.TeamMember, 0, len(grants)+1)
	out = append(out, dto.TeamMember{UserID: streamerID, Name: grants[streamerID].Name, Role: dto.RoleStreamer})
	for id, g := range grants {
		if id != streamerID {
			out = append(out, dto.TeamMember{UserID: id, Name: g.Name, Role: dto.RoleModerator})
		}
	}
	slices.SortFunc(out[1:], func(a, b dto.TeamMember) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.UserID, b.UserID))
	})
	return out
}

// spinDTO is the auction wheel's latest spin as clients see it, or nil. eff is
// auction.Effective(s.Lots).
func spinDTO(s *auction.Auction, eff []int64) *dto.Spin {
	if s.Spin == nil {
		return nil
	}
	out := dto.NewSpin(*s.Spin, auction.SpinCurrentIn(s, eff))
	return &out
}

func meta(s *auction.Auction) dto.AuctionMeta {
	m := dto.AuctionMeta{
		ID: s.ID, Name: s.Name, Type: s.Type, TypeLabel: s.TypeLabel,
		Status: string(s.Status), CreatedAt: s.CreatedAt,
	}
	if !s.EndedAt.IsZero() {
		t := s.EndedAt
		m.EndedAt = &t
	}
	if s.Winner != nil {
		m.Winner = winnerDTO(*s.Winner)
	}
	return m
}

func winnerDTO(w auction.Winner) *dto.Winner {
	return &dto.Winner{
		LotID: w.LotID, LotName: w.LotName, Total: w.Total, Effective: w.Effective, Method: string(w.Method),
		PoolTotal: w.PoolTotal, AtOrBelow: w.AtOrBelow, SpinSeq: w.SpinSeq,
	}
}

func timerDTO(t auction.Timer) dto.Timer {
	out := dto.Timer{State: string(t.State), RemainingMs: t.RemainingMs, RunMs: t.RunMs}
	if !t.EndsAt.IsZero() {
		out.EndsAtMs = t.EndsAt.UnixMilli()
	}
	if !t.RunningSince.IsZero() {
		out.RunningSinceMs = t.RunningSince.UnixMilli()
	}
	return out
}

func summaryDTO(r summaryRow) dto.AuctionSummary {
	out := dto.AuctionSummary{
		ID: r.ID, Name: r.Name, Type: r.Type, TypeLabel: r.TypeLabel, Status: r.Status,
		CreatedAt: r.CreatedAt, EndedAt: r.EndedAt, LotCount: r.LotCount, BidCount: r.BidCount, Total: r.Total,
		Hidden: r.Hidden,
	}
	if r.EndMethod != nil {
		w := &dto.Winner{
			LotID: r.WinnerLotID, LotName: r.WinnerName, Method: *r.EndMethod, Effective: r.WinnerEffective,
			PoolTotal: r.WinnerPool, AtOrBelow: r.WinnerAtOrBelow, SpinSeq: r.WinnerSpinSeq,
		}
		if r.WinnerTotal != nil {
			w.Total = *r.WinnerTotal
		}
		out.Winner = w
	}
	return out
}

// summaryFromState is the row of a just-created auction.
func summaryFromState(s auction.Summary) dto.AuctionSummary {
	return dto.AuctionSummary{
		ID: s.ID, Name: s.Name, Type: s.Type, TypeLabel: s.TypeLabel, Status: string(s.Status),
		CreatedAt: s.CreatedAt.UTC(),
	}
}

// viewKeys lists the participants and message keys of every bid in s and of the extra
// bids (those carried by tail events, which undo can bring back).
func viewKeys(s *auction.Auction, extra []auction.Bid) (ids, keys []string) {
	seenID, seenKey := map[string]bool{}, map[string]bool{}
	add := func(b auction.Bid) {
		if b.ParticipantID != "" && !seenID[b.ParticipantID] {
			seenID[b.ParticipantID] = true
			ids = append(ids, b.ParticipantID)
		}
		if k := dto.MessageKey(b); !seenKey[k] {
			seenKey[k] = true
			keys = append(keys, k)
		}
	}
	for _, l := range s.Lots {
		for _, b := range l.Bids {
			add(b)
		}
	}
	for _, b := range s.Pending {
		add(b)
	}
	for _, b := range extra {
		add(b)
	}
	slices.Sort(keys)
	return ids, keys
}

// tailBids returns every bid the events carry in their payloads: the bids of a deleted or
// replaced lot, a removed or moved bid, the parts of a split. Undo restores them, so their
// names and messages must stay known (M1 review H3).
func tailBids(events []auction.Event) []auction.Bid {
	var out []auction.Bid
	for _, e := range events {
		if e.Payload != nil {
			walkBids(reflect.ValueOf(e.Payload), func(b auction.Bid) { out = append(out, b) })
		}
	}
	return out
}

var bidType = reflect.TypeFor[auction.Bid]()

// walkBids calls fn for every auction.Bid reachable from v through exported fields, slices,
// arrays, maps, pointers and interfaces. Types that cannot hold a bid are skipped.
func walkBids(v reflect.Value, fn func(auction.Bid)) {
	if !mayHoldBid(v.Type()) {
		return
	}
	switch v.Kind() {
	case reflect.Interface, reflect.Pointer:
		if !v.IsNil() {
			walkBids(v.Elem(), fn)
		}
	case reflect.Struct:
		if v.Type() == bidType {
			fn(v.Interface().(auction.Bid))
			return
		}
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				walkBids(v.Field(i), fn)
			}
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			walkBids(v.Index(i), fn)
		}
	case reflect.Map:
		for it := v.MapRange(); it.Next(); {
			walkBids(it.Value(), fn)
		}
	}
}

var holdsBid sync.Map // reflect.Type → bool

// mayHoldBid reports whether a value of type t can contain an auction.Bid (interfaces may).
func mayHoldBid(t reflect.Type) bool {
	if v, ok := holdsBid.Load(t); ok {
		return v.(bool)
	}
	r := holdsBidOf(t, map[reflect.Type]bool{})
	holdsBid.Store(t, r)
	return r
}

func holdsBidOf(t reflect.Type, visiting map[reflect.Type]bool) bool {
	if t == bidType {
		return true
	}
	if visiting[t] {
		return false // a recursive type: the other branches decide
	}
	visiting[t] = true
	switch t.Kind() {
	case reflect.Interface:
		return true
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		return holdsBidOf(t.Elem(), visiting)
	case reflect.Struct:
		for i := range t.NumField() {
			if f := t.Field(i); f.IsExported() && holdsBidOf(f.Type, visiting) {
				return true
			}
		}
	}
	return false
}
