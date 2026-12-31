package auction

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
)

var (
	hades = CheckItem{ID: "Q1", Title: "Hades", Type: "games", Year: 2020,
		Links: []Link{{Kind: "steam", URL: "https://store.steampowered.com/app/1145360"}}}
	stray = CheckItem{ID: "Q2", Title: "Stray", Type: "games", Year: 2022}
)

func aiHarness(t testing.TB) *harness {
	h := newHarness(t)
	h.intake = IntakeRules{AutoAdd: AutoAddAlways, NameFrom: NameFromMessage, AI: AIIntake{On: true}}
	return h
}

// receiveChecked delivers a paid bid and returns the run of its check (0 = none started).
func (h *harness) receiveChecked(id, message string) int64 {
	h.t.Helper()
	in := incoming(id, 500, message)
	d, err := DecideCommand(h.state, ReceiveBidCommand(in), h.ctx(twitch))
	if err != nil {
		h.t.Fatal(err)
	}
	h.applyAll(d.Events)
	h.tick()
	if len(d.Checks) == 0 {
		return 0
	}
	if len(d.Checks) != 1 || d.Checks[0].InboxID != id || d.Checks[0].Run != h.state.Checks[id].Run {
		h.t.Fatalf("check requests = %+v, check = %+v", d.Checks, h.state.Checks[id])
	}
	return d.Checks[0].Run
}

func result(route CheckRoute, score int, item CheckItem) BidCheck {
	return BidCheck{State: CheckDone, Route: route, Score: score, Item: &item}
}

func (h *harness) finish(id string, run int64, c BidCheck) []Event {
	h.t.Helper()
	return h.do(aiActor, ApplyCheckCommand(id, run, c, nil))
}

var aiActor = Actor{Kind: ActorAI}

func pendingIDs(s Auction) []string { return bidIDs(s.Pending) }

func TestCheckStartsWhenAIApplies(t *testing.T) {
	for name, tc := range map[string]struct {
		change  func(*harness)
		message string
		checked bool
		placed  bool
	}{
		"AI on":                    {nil, "хадес", true, false},
		"exact name joins at once": {func(h *harness) { h.do(streamer, AddLot{Name: "Hades"}) }, " hades", false, true},
		"never: no exact join":     {func(h *harness) { h.do(streamer, AddLot{Name: "Hades"}); h.intake.AutoAdd = AutoAddNever }, "hades", true, false},
		"AI off":                   {func(h *harness) { h.intake.AI.On = false }, "хадес", false, true},
		"below the minimum":        {func(h *harness) { h.intake.AI.MinAmount = 501 }, "хадес", false, true},
		"at the minimum":           {func(h *harness) { h.intake.AI.MinAmount = 500 }, "хадес", true, false},
		"names from the viewer":    {func(h *harness) { h.intake.NameFrom = NameFromUsername }, "хадес", false, true},
		"unsupported type":         {func(h *harness) { h.do(streamer, SetAuctionType{Type: "videos"}) }, "хадес", false, true},
		"custom type":              {func(h *harness) { h.do(streamer, SetAuctionType{Type: "custom:x", TypeLabel: "X"}) }, "хадес", false, true},
		"too long for a lot name":  {nil, strings.Repeat("a ", 150), true, false},
		"no message":               {nil, "", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			h := aiHarness(t)
			if tc.change != nil {
				tc.change(h)
			}
			run := h.receiveChecked("in-1", tc.message)
			if (run != 0) != tc.checked {
				t.Errorf("run = %d, want checked %v", run, tc.checked)
			}
			if c, ok := h.state.Checks["in-1"]; ok != tc.checked || (ok && c.State != CheckRunning) {
				t.Errorf("check = %+v, %v", c, ok)
			}
			if placed := len(h.state.Pending) == 0; placed != tc.placed {
				t.Errorf("placed = %v, want %v", placed, tc.placed)
			}
		})
	}
}

func TestCheckRoutes(t *testing.T) {
	existing := func(name string) func(*harness) {
		return func(h *harness) { h.do(streamer, AddLot{Name: name}) }
	}
	for name, tc := range map[string]struct {
		prepare func(*harness)
		check   BidCheck
		lot     string // "" = stays in the queue
		lots    int
	}{
		"add creates the lot":            {nil, result(RouteAdd, 9, hades), "Hades", 1},
		"add joins the same name":        {existing("HADES "), result(RouteAdd, 9, hades), "HADES", 1},
		"add ignores auto-add never":     {func(h *harness) { h.intake.AutoAdd = AutoAddNever }, result(RouteAdd, 9, hades), "Hades", 1},
		"review waits":                   {existing("Hades"), result(RouteReview, 9, hades), "", 1},
		"rejected waits":                 {existing("Hades"), result(RouteRejected, 1, hades), "", 1},
		"unavailable waits":              {nil, BidCheck{State: CheckUnavailable, Reason: ReasonTimeout}, "", 0},
		"links, always":                  {nil, result(RouteLinks, 0, hades), "Hades", 1},
		"links, when it matches, none":   {func(h *harness) { h.intake.AutoAdd = AutoAddWhenMatches }, result(RouteLinks, 0, hades), "", 0},
		"links, when it matches, joined": {func(h *harness) { existing("hades")(h); h.intake.AutoAdd = AutoAddWhenMatches }, result(RouteLinks, 0, hades), "hades", 1},
		"links, never":                   {func(h *harness) { existing("hades")(h); h.intake.AutoAdd = AutoAddNever }, result(RouteLinks, 0, hades), "", 1},
		"AI turned off meanwhile":        {func(h *harness) { h.intake.AI.On = false }, result(RouteAdd, 9, hades), "", 0},
		"no room for a lot":              {func(h *harness) { h.do(streamer, AddLot{Name: "x"}); h.ent.MaxLots = 1 }, result(RouteAdd, 9, hades), "", 1},
	} {
		t.Run(name, func(t *testing.T) {
			h := aiHarness(t)
			run := h.receiveChecked("in-1", "хадес")
			if tc.prepare != nil {
				tc.prepare(h)
			}
			h.finish("in-1", run, tc.check)
			if len(h.state.Lots) != tc.lots {
				t.Errorf("lots = %s, want %d", lotNames(h.state), tc.lots)
			}
			if tc.lot == "" {
				if !slices.Equal(pendingIDs(h.state), []string{"in-1"}) {
					t.Errorf("the bid left the queue: %s", lotNames(h.state))
				}
			} else if l := h.lotByName(tc.lot); len(l.Bids) != 1 || l.Bids[0].PlacedBy != "auto" {
				t.Errorf("lot %s = %+v", tc.lot, l)
			}
			got := h.state.Checks["in-1"]
			want := tc.check
			want.Run = run
			if !reflect.DeepEqual(got, want) {
				t.Errorf("check = %+v, want %+v", got, want)
			}
			replayEquals(t, h)
		})
	}
}

func TestLotOfAnExclusiveCarriesTheConsole(t *testing.T) {
	h := aiHarness(t)
	bloodborne := CheckItem{ID: "Q2", Title: "Bloodborne", Type: "games", Exclusive: ExclusivePlayStation}
	h.finish("in-1", h.receiveChecked("in-1", "бладборн"), result(RouteAdd, 9, bloodborne))
	if got := h.state.Lots[0].Exclusive; got != ExclusivePlayStation {
		t.Errorf("exclusive = %q", got)
	}
	for _, bad := range []CheckItem{
		{ID: "Q3", Title: "X", Type: "games", Exclusive: "sega"},
		{ID: "Q3", Title: "X", Type: "movies", Exclusive: ExclusiveXbox},
	} {
		if err := result(RouteAdd, 9, bad).validate(); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestCheckedLotIsTheCatalogueTitle(t *testing.T) {
	h := aiHarness(t)
	h.finish("in-1", h.receiveChecked("in-1", "хадес"), result(RouteAdd, 9, hades))
	l := h.state.Lots[0]
	if l.Name != "Hades" || l.Type != "games" || l.ItemID != "Q1" || !slices.Equal(l.Links, hades.Links) {
		t.Errorf("lot = %+v", l)
	}
	// The same title joins it, also after a rename.
	h.do(streamer, RenameLot{LotID: l.ID, Name: "My favourite"})
	h.finish("in-2", h.receiveChecked("in-2", "hades 1"), result(RouteAdd, 9, hades))
	if len(h.state.Lots) != 1 || len(h.state.Lots[0].Bids) != 2 {
		t.Errorf("the same title made a second lot: %s", lotNames(h.state))
	}
	// A lot from a save has no item id, but the same link.
	h2 := aiHarness(t)
	h2.do(streamer, ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "Хадес", Links: hades.Links}}})
	h2.finish("in-1", h2.receiveChecked("in-1", "hades"), result(RouteAdd, 9, hades))
	if len(h2.state.Lots) != 1 {
		t.Errorf("the same link made a second lot: %s", lotNames(h2.state))
	}
}

func TestCheckKeepsRemakesApart(t *testing.T) {
	h := aiHarness(t)
	old := CheckItem{ID: "Q10", Title: "Resident Evil 4", Type: "games", Year: 2005}
	remake := CheckItem{ID: "Q11", Title: "Resident Evil 4", Type: "games", Year: 2023}
	h.finish("in-1", h.receiveChecked("in-1", "re4 original"), result(RouteAdd, 9, old))
	h.finish("in-2", h.receiveChecked("in-2", "re4 remake"), result(RouteAdd, 9, remake))
	h.finish("in-3", h.receiveChecked("in-3", "re4 remake!"), result(RouteAdd, 9, remake))
	if len(h.state.Lots) != 2 || h.state.Lots[1].Name != "Resident Evil 4 (2023)" || len(h.state.Lots[1].Bids) != 2 {
		t.Errorf("lots = %s", lotNames(h.state))
	}
}

func TestLateResultsMoveNothing(t *testing.T) {
	place := func(h *harness) {
		h.do(streamer, PlacePendingBid{BidID: "in-1", LotID: h.addLot("Other", 0).ID})
	}
	for name, tc := range map[string]struct {
		act      func(*harness)
		attached bool
	}{
		"placed by a person": {place, true},
		"split": {func(h *harness) {
			a, b := h.addLot("A", 0), h.addLot("B", 0)
			h.do(streamer, SplitBid{BidID: "in-1", Parts: []SplitPart{{LotID: a.ID, Amount: 200}, {LotID: b.ID, Amount: 300}}})
		}, true},
		"refunded": {func(h *harness) { h.do(streamer, DeletePendingBid{BidID: "in-1", PaidBids: PaidRefund}) }, false},
		"canceled": {func(h *harness) { h.do(twitch, CanceledOnTwitchCommand("in-1")) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			h := aiHarness(t)
			run := h.receiveChecked("in-1", "хадес")
			tc.act(h)
			lots := h.state.Clone().Lots
			events := h.finish("in-1", run, result(RouteAdd, 9, hades))
			if !reflect.DeepEqual(lots, h.state.Lots) {
				t.Errorf("the lots changed: %s", lotNames(h.state))
			}
			if _, ok := h.state.Checks["in-1"]; ok != tc.attached || (len(events) == 1) != tc.attached {
				t.Errorf("attached = %v with %d events, want %v", ok, len(events), tc.attached)
			}
		})
	}
	t.Run("twice, and for another run", func(t *testing.T) {
		h := aiHarness(t)
		run := h.receiveChecked("in-1", "хадес")
		if ev := h.finish("in-1", run+1, result(RouteAdd, 9, hades)); len(ev) != 0 {
			t.Errorf("a result for another run was used: %v", eventTypes(ev))
		}
		h.finish("in-1", run, result(RouteReview, 5, hades))
		if ev := h.finish("in-1", run, result(RouteAdd, 9, hades)); len(ev) != 0 {
			t.Errorf("a second result was used: %v", eventTypes(ev))
		}
	})
}

func TestUndoOfAnAIPlacementKeepsTheResult(t *testing.T) {
	h := aiHarness(t)
	run := h.receiveChecked("in-1", "хадес")
	events := h.finish("in-1", run, result(RouteAdd, 9, hades))
	targets := CommandTargets(events)
	if _, err := h.undo(streamer, targets...); err != nil {
		t.Fatal(err)
	}
	if len(h.state.Lots) != 0 || !slices.Equal(pendingIDs(h.state), []string{"in-1"}) {
		t.Fatalf("after undo: %s, queue %v", lotNames(h.state), pendingIDs(h.state))
	}
	if c := h.state.Checks["in-1"]; c.State != CheckDone || c.Score != 9 {
		t.Errorf("check = %+v", c)
	}
	if _, err := h.undo(streamer, events[0].Seq); CodeOf(err) != CodeNotInvertible {
		t.Errorf("undo of BidChecked: %v", err)
	}
}

func TestRollbackKeepsTheNewestResult(t *testing.T) {
	h := aiHarness(t)
	h.addLot("A", 0)
	before := h.state.Seq
	run := h.receiveChecked("in-1", "хадес")
	h.finish("in-1", run, result(RouteAdd, 9, hades))
	h.do(streamer, Rollback{ToSeq: before, SeenSeq: h.state.Seq})
	if !slices.Equal(pendingIDs(h.state), []string{"in-1"}) || h.state.Checks["in-1"].Score != 9 {
		t.Errorf("queue %v, check %+v", pendingIDs(h.state), h.state.Checks["in-1"])
	}
}

func TestAutomaticRefund(t *testing.T) {
	fact := CheckVerdict{RuleID: "r", Text: "No horror", Hard: true, Result: "fail", Value: "horror"}
	soft := CheckVerdict{RuleID: "s", Text: "Short", Result: "fail", Value: "40 h"}
	guess := soft
	guess.Estimate = true
	hardGuess := fact
	hardGuess.Estimate = true
	for name, tc := range map[string]struct {
		on       bool
		source   Source
		route    CheckRoute
		verdicts []CheckVerdict
		refunded bool
	}{
		"hard rule broken by a fact":    {true, SourceTwitch, RouteRejected, []CheckVerdict{fact, guess}, true},
		"low score without estimates":   {true, SourceTwitch, RouteRejected, []CheckVerdict{soft}, true},
		"low score with an estimate":    {true, SourceTwitch, RouteRejected, []CheckVerdict{guess}, false},
		"hard rule broken by a guess":   {true, SourceTwitch, RouteRejected, []CheckVerdict{hardGuess}, false},
		"turned off":                    {false, SourceTwitch, RouteRejected, []CheckVerdict{fact}, false},
		"for review only":               {true, SourceTwitch, RouteReview, []CheckVerdict{fact}, false},
		"money cannot be given back":    {true, SourceDonationAlerts, RouteRejected, []CheckVerdict{fact}, false},
		"rejected without any verdicts": {true, SourceTwitch, RouteRejected, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			h := aiHarness(t)
			h.intake.AI.AutoRefund, h.intake.AI.Version = tc.on, 7
			in := incoming("in-1", 500, "хадес")
			in.Source = tc.source
			h.do(twitch, ReceiveBidCommand(in))
			c := result(RouteRejected, 1, hades)
			c.Route, c.Verdicts = tc.route, tc.verdicts
			events := h.finish("in-1", h.state.Checks["in-1"].Run, c)
			if refunded := len(h.redemptions) == 1 && h.redemptions[0].Status == RedemptionCanceled; refunded != tc.refunded {
				t.Fatalf("redemptions = %+v, want refunded %v", h.redemptions, tc.refunded)
			}
			if gone := len(h.state.Pending) == 0; gone != tc.refunded {
				t.Errorf("gone = %v", gone)
			}
			if v := events[0].Payload.(BidChecked).RefundVersion; (v == 7) != tc.refunded {
				t.Errorf("refund version = %d", v)
			}
			if len(h.state.Checks) != len(h.state.Pending) {
				t.Errorf("checks = %+v", h.state.Checks)
			}
		})
	}
}

func TestPersonReviewsACheck(t *testing.T) {
	reviewer := Actor{Kind: ActorModerator, ID: "mod-a", Permissions: PermReviewAI}
	h := aiHarness(t)
	run := h.receiveChecked("in-1", "стрей или хадес")
	for _, cmd := range []Command{OverrideCheck{BidID: "in-1", Score: 5}, RecheckBid{BidID: "in-1"}, ChooseCheckItem{BidID: "in-1", ItemID: "Q1"}} {
		if _, err := h.try(reviewer, cmd); CodeOf(err) != CodeConflict {
			t.Errorf("%T while checking: %v", cmd, err)
		}
	}
	first := result(RouteReview, 6, hades)
	first.Candidates = []CheckItem{hades, stray}
	h.finish("in-1", run, first)
	checked := h.state.Checks["in-1"]

	// A person's score.
	ev := h.do(reviewer, OverrideCheck{BidID: "in-1", Score: 9})
	if c := h.state.Checks["in-1"]; c.Override != 9 || c.Score != 6 || len(h.state.Pending) != 1 {
		t.Errorf("after the override: %+v", c)
	}
	if again := h.do(reviewer, OverrideCheck{BidID: "in-1", Score: 9}); len(again) != 0 {
		t.Error("the same score again made an event")
	}
	if _, err := h.undo(reviewer, ev[0].Seq); err != nil || !reflect.DeepEqual(h.state.Checks["in-1"], checked) {
		t.Errorf("undo of the override: %v, %+v", err, h.state.Checks["in-1"])
	}
	for _, score := range []int{0, 11, -1} {
		if _, err := h.try(reviewer, OverrideCheck{BidID: "in-1", Score: score}); CodeOf(err) != CodeInvalid {
			t.Errorf("score %d: %v", score, err)
		}
	}

	// Another title: judged again, never placed by itself.
	if _, err := h.try(reviewer, ChooseCheckItem{BidID: "in-1", ItemID: "Q999"}); CodeOf(err) != CodeNotFound {
		t.Errorf("an unknown title: %v", err)
	}
	d, err := DecideCommand(h.state, ChooseCheckItem{BidID: "in-1", ItemID: "Q2"}, h.ctx(reviewer))
	if err != nil || len(d.Checks) != 1 || d.Checks[0].ItemID != "Q2" {
		t.Fatalf("choose: %+v, %v", d.Checks, err)
	}
	h.applyAll(d.Events)
	c := h.state.Checks["in-1"]
	if c.State != CheckRunning || !c.Recheck || c.Item.ID != "Q2" || len(c.Candidates) != 2 {
		t.Errorf("chosen = %+v", c)
	}
	h.finish("in-1", c.Run, result(RouteAdd, 10, stray))
	if c := h.state.Checks["in-1"]; len(h.state.Pending) != 1 || c.Score != 10 || len(c.Candidates) != 2 {
		t.Errorf("after choosing: queue %v, %+v", pendingIDs(h.state), c)
	}
	if _, err := h.undo(reviewer, d.Events[0].Seq); err != nil || !reflect.DeepEqual(h.state.Checks["in-1"], checked) {
		t.Errorf("undo of the choice: %v, %+v", err, h.state.Checks["in-1"])
	}

	// The late answer to an undone choice is dropped.
	d, _ = DecideCommand(h.state, RecheckBid{BidID: "in-1"}, h.ctx(reviewer))
	h.applyAll(d.Events)
	if _, err := h.undo(reviewer, d.Events[0].Seq); err != nil {
		t.Fatal(err)
	}
	if ev := h.finish("in-1", d.Checks[0].Run, result(RouteAdd, 10, stray)); len(ev) != 0 || !reflect.DeepEqual(h.state.Checks["in-1"], checked) {
		t.Errorf("a late answer was used: %v", eventTypes(ev))
	}
	replayEquals(t, h)
}

func TestRecheckOfAnUncheckedBid(t *testing.T) {
	h := aiHarness(t)
	h.intake.AI.On, h.intake.AutoAdd = false, AutoAddNever
	h.receiveChecked("in-1", "хадес")
	if _, err := h.try(streamer, RecheckBid{BidID: "in-1"}); CodeOf(err) != CodeConflict {
		t.Errorf("AI is off: %v", err)
	}
	h.intake.AI.On = true
	ev := h.do(streamer, RecheckBid{BidID: "in-1"})
	if h.state.Checks["in-1"].State != CheckRunning {
		t.Fatalf("check = %+v", h.state.Checks["in-1"])
	}
	if _, err := h.undo(streamer, ev[0].Seq); err != nil || len(h.state.Checks) != 0 {
		t.Errorf("undo: %v, %+v", err, h.state.Checks)
	}
	if _, err := h.try(streamer, RecheckBid{BidID: "nope"}); CodeOf(err) != CodeNotFound {
		t.Errorf("an unknown bid: %v", err)
	}
}

// A bid typed in by hand is checked like a paid one, but stays where the person put it.
func TestCheckOfABidAddedByHand(t *testing.T) {
	h := aiHarness(t)
	add := AddPendingBid{Nickname: "v", ParticipantID: "p-v", Message: "закинь на хадес", Amount: 5}
	d, err := DecideCommand(h.state, add, h.ctx(streamer))
	if err != nil {
		t.Fatal(err)
	}
	h.applyAll(d.Events)
	id := h.state.Pending[0].ID
	if len(d.Checks) != 1 || d.Checks[0].InboxID != id || h.state.Checks[id].State != CheckRunning {
		t.Fatalf("requests %+v, check %+v", d.Checks, h.state.Checks[id])
	}
	h.finish(id, d.Checks[0].Run, result(RouteAdd, 9, hades))
	if len(h.state.Pending) != 1 || h.state.Checks[id].Item.ID != hades.ID {
		t.Fatalf("pending %v, check %+v", pendingIDs(h.state), h.state.Checks[id])
	}
	want := h.state.Checks[id]
	del := h.do(streamer, DeletePendingBid{BidID: id})
	if len(h.state.Checks) != 0 {
		t.Errorf("a check without a bid: %+v", h.state.Checks)
	}
	if _, err := h.undo(streamer, del[0].Seq); err != nil || !reflect.DeepEqual(h.state.Checks[id], want) {
		t.Errorf("undo of the delete: %v, %+v", err, h.state.Checks[id])
	}
	// Placed, taken out of the lot and put back.
	h.do(streamer, CreateLotFromBid{BidID: id, Name: "Hades", ItemID: hades.ID})
	lot := h.state.Lots[0]
	if lot.ItemID != hades.ID || len(lot.Links) != 1 {
		t.Errorf("lot = %+v", lot)
	}
	rm := h.do(streamer, RemoveBid{LotID: lot.ID, BidID: id})
	if _, err := h.undo(streamer, rm[0].Seq); err != nil || !reflect.DeepEqual(h.state.Checks[id], want) {
		t.Errorf("undo of the removal: %v, %+v", err, h.state.Checks[id])
	}

	// Deleted while it was checked: the late result is dropped, so undo starts a new check.
	h.do(streamer, add)
	id = h.state.Pending[0].ID
	run := h.state.Checks[id].Run
	del = h.do(streamer, DeletePendingBid{BidID: id})
	if ev := h.finish(id, run, result(RouteAdd, 9, hades)); len(ev) != 0 {
		t.Errorf("late result: %+v", ev)
	}
	if _, err := h.undo(streamer, del[0].Seq); err != nil || h.state.Checks[id].State != CheckRunning || h.state.Checks[id].Run <= run {
		t.Errorf("undo: %v, %+v", err, h.state.Checks[id])
	}
	// A rollback to before a bid was typed in takes its check along.
	h.do(streamer, Rollback{ToSeq: 1, SeenSeq: h.state.Seq})
	if len(h.state.Checks) != 0 {
		t.Errorf("after a rollback: %+v", h.state.Checks)
	}

	h.intake.AI.MinAmount = 6
	h.do(streamer, add)
	h.do(streamer, AddPendingBid{Nickname: "v", Amount: 50})
	if len(h.state.Checks) != 0 {
		t.Errorf("too small, or without a message: %+v", h.state.Checks)
	}
	replayEquals(t, h)
}

// The guess is made from the viewer's message: it goes to the message's row, never to an event.
func TestGuessStaysOutOfEvents(t *testing.T) {
	h := aiHarness(t)
	run := h.receiveChecked("in-1", "x")
	guess := &CheckGuess{Title: "Secret Game", Type: "games", Year: 2027}
	none := BidCheck{State: CheckUnavailable, Reason: ReasonNotFound}
	d, err := DecideCommand(h.state, ApplyCheckCommand("in-1", run, none, guess), h.ctx(aiActor))
	if err != nil || len(d.Texts) != 1 || !d.Texts[0].Checked || d.Texts[0].BidID != "in-1" || d.Texts[0].Guess != guess {
		t.Fatalf("%v, texts %+v", err, d.Texts)
	}
	if raw, _ := json.Marshal(d.Events); len(d.Events) != 1 || strings.Contains(string(raw), "Secret") {
		t.Errorf("events = %s", raw)
	}
	h.applyAll(d.Events)
	if d, err := DecideCommand(h.state, ApplyCheckCommand("in-1", run, none, guess), h.ctx(aiActor)); err != nil || len(d.Texts) != 0 {
		t.Errorf("twice: %v, %+v", err, d.Texts)
	}
	for _, bad := range []CheckGuess{{Title: "a\nb", Type: "games"}, {Title: "A", Type: "videos"}, {Type: "games"}} {
		if _, err := h.try(aiActor, ApplyCheckCommand("in-1", run, none, &bad)); CodeOf(err) != CodeInvalid {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

func TestCreateLotFromACheckedBid(t *testing.T) {
	h := aiHarness(t)
	c := result(RouteReview, 5, hades)
	c.Candidates = []CheckItem{hades, stray}
	h.finish("in-1", h.receiveChecked("in-1", "стрей"), c)
	if _, err := h.try(streamer, CreateLotFromBid{BidID: "in-1", Name: "X", ItemID: "Q999"}); CodeOf(err) != CodeNotFound {
		t.Errorf("an unknown title: %v", err)
	}
	h.do(streamer, CreateLotFromBid{BidID: "in-1", Name: "Stray!", ItemID: "Q2"})
	if l := h.state.Lots[0]; l.Name != "Stray!" || l.ItemID != "Q2" || l.Type != "games" {
		t.Errorf("lot = %+v", l)
	}
}

func TestApplyCheckRefusesNonsense(t *testing.T) {
	h := aiHarness(t)
	run := h.receiveChecked("in-1", "хадес")
	long := hades
	long.Title = strings.Repeat("a", MaxLotNameLength+1)
	badURL := hades
	badURL.Links = []Link{{Kind: "steam", URL: "javascript:alert(1)"}}
	for name, c := range map[string]BidCheck{
		"still running":       {State: CheckRunning},
		"no route":            {State: CheckDone, Item: &hades},
		"no title":            {State: CheckDone, Route: RouteAdd, Score: 9},
		"score 11":            result(RouteAdd, 11, hades),
		"unknown route":       result("maybe", 5, hades),
		"no reason":           {State: CheckUnavailable},
		"long title":          result(RouteAdd, 9, long),
		"unsafe link":         result(RouteAdd, 9, badURL),
		"too many candidates": {State: CheckDone, Route: RouteReview, Candidates: []CheckItem{hades, stray, hades, stray}},
	} {
		if _, err := h.try(aiActor, ApplyCheckCommand("in-1", run, c, nil)); CodeOf(err) != CodeInvalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	h.finish("in-1", run, BidCheck{State: CheckDone, Route: RouteReview, Candidates: []CheckItem{hades, stray}})
}

func TestCheckEventsHoldNoMessage(t *testing.T) {
	h := aiHarness(t)
	h.finish("in-1", h.receiveChecked("in-1", "секретное сообщение"), result(RouteAdd, 9, hades))
	data, err := json.Marshal(h.log)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "секретное") {
		t.Error("the log holds the message")
	}
}

// TestPropertyChecks mixes checks into random commands: results arrive late, twice or for
// another run, people review them, undo and roll back. Invariants and touches are checked
// after every event (applyAll), the log must replay to the same state, and no payment is lost.
func TestPropertyChecks(t *testing.T) {
	var placed, refunded, reviewed, undone atomicCounter
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(150) {
			t.Run(fmt.Sprint("seed-", seed), func(t *testing.T) {
				t.Parallel()
				g := newGenerator(t, seed+90_000)
				h, r := g.h, g.rng
				h.intake = IntakeRules{
					AutoAdd: []AutoAdd{AutoAddAlways, AutoAddWhenMatches, AutoAddNever}[seed%3],
					AI:      AIIntake{On: true, AutoRefund: seed%2 == 0, Version: 3},
				}
				paid, n := map[string]int64{}, 0
				for step := range 150 {
					if h.state.Status != StatusLive {
						break
					}
					from := len(h.log)
					switch k := r.IntN(13); {
					case k == 12:
						_, _ = h.try(streamer, AddPendingBid{Nickname: "v", Amount: int64(r.IntN(90) + 1), Message: fmt.Sprint("game ", r.IntN(4))})
					case k < 3:
						n++
						in := incoming(fmt.Sprint("in-", n), int64(r.IntN(900)+1), fmt.Sprint("game ", r.IntN(4)))
						if _, err := h.try(twitch, ReceiveBidCommand(in)); err == nil {
							paid[in.InboxID] = in.Amount
						}
					case k < 6:
						// Any check, also of a bid that has moved on; now and then for another run.
						if ids := slices.Sorted(maps.Keys(h.state.Checks)); len(ids) > 0 {
							id := ids[r.IntN(len(ids))]
							h.do(aiActor, ApplyCheckCommand(id, h.state.Checks[id].Run-int64(r.IntN(6)/5), g.checkResult(), nil))
						}
					case k < 8:
						if actor, cmd, ok := g.checkCommand(); ok {
							if _, err := h.try(actor, cmd); err == nil && actor == streamer {
								reviewed.add(1)
							}
						}
					case k == 8 && len(h.log) > 1:
						target := h.log[r.IntN(len(h.log))]
						if target.Causation == 0 {
							group := append([]int64{target.Seq}, dependents(h.log, []int64{target.Seq})...)
							if _, err := h.undo(streamer, group...); err == nil {
								undone.add(1)
							}
						}
					case k == 9 && r.IntN(4) == 0 && h.state.Seq > 2:
						_, _ = h.try(streamer, Rollback{ToSeq: 1 + r.Int64N(h.state.Seq-1), SeenSeq: h.state.Seq})
					default:
						actor, cmd := g.command()
						_, _ = h.try(actor, cmd)
					}
					for i, e := range h.log[from:] {
						if _, ok := e.Payload.(BidChecked); ok && len(h.log[from:]) > i+1 {
							if h.log[from+i+1].Type == EventPaidBidsRemoved {
								refunded.add(1)
							} else {
								placed.add(1)
							}
						}
					}
					checkPaidLedger(t, h, paid, fmt.Sprint("step ", step))
				}
				replayEquals(t, h)
			})
		}
	})
	if placed.load() == 0 || refunded.load() == 0 || reviewed.load() == 0 || undone.load() == 0 {
		t.Fatalf("placed %d, refunded %d, reviewed %d, undone %d: widen the generator", placed.load(), refunded.load(), reviewed.load(), undone.load())
	}
	t.Logf("placed %d, refunded %d, reviewed %d, undone %d", placed.load(), refunded.load(), reviewed.load(), undone.load())
}
