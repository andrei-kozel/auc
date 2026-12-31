package auction

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestEventJSONRoundTrip(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddLot{Name: "A", Amount: 10})
	lot := h.state.Lots[0]
	h.do(streamer, RenameLot{LotID: lot.ID, Name: "B"})
	h.do(streamer, RemoveBid{LotID: lot.ID, BidID: lot.Bids[0].ID})
	h.do(streamer, DeleteLot{LotID: lot.ID})
	if _, err := h.undo(streamer, h.log[len(h.log)-1].Seq); err != nil {
		t.Fatal(err)
	}

	for _, e := range h.log {
		data, err := json.Marshal(e)
		if err != nil {
			t.Fatalf("marshal %s: %v", e.Type, err)
		}
		var back Event
		if err := json.Unmarshal(data, &back); err != nil {
			t.Fatalf("unmarshal %s: %v\n%s", e.Type, err, data)
		}
		if !reflect.DeepEqual(e, back) {
			t.Errorf("%s round trip differs:\n got %+v\nwant %+v", e.Type, back, e)
		}
	}
}

func TestEventJSONHasNoPersonalData(t *testing.T) {
	for seed := range uint64(20) {
		g := newGenerator(t, seed)
		g.withEnd = true
		for range 150 {
			_, cmd := g.command()
			_, _ = g.h.try(streamer, cmd)
		}
		data, err := json.Marshal(g.h.log)
		if err != nil {
			t.Fatal(err)
		}
		snap, err := json.Marshal(g.h.state)
		if err != nil {
			t.Fatal(err)
		}
		for _, blob := range []string{string(data), string(snap)} {
			// Typed nicknames ("Viewer 3") and messages ("msg 1") must not leak into events or
			// snapshots; only participant ids ("p-name:viewer 3") may.
			lower := strings.ToLower(blob)
			for _, banned := range []string{"nickname", "message", "permissions", "\"viewer ", "msg "} {
				if strings.Contains(lower, banned) {
					t.Fatalf("seed %d: JSON contains %q", seed, banned)
				}
			}
		}
	}
}

func TestEventJSONRejectsUnknownAndNewerVersions(t *testing.T) {
	var e Event
	if err := json.Unmarshal([]byte(`{"seq":1,"type":"Bogus","v":1,"payload":{}}`), &e); err == nil {
		t.Error("unknown type accepted")
	}
	if err := json.Unmarshal([]byte(`{"seq":1,"type":"LotRenamed","v":99,"payload":{}}`), &e); err == nil {
		t.Error("newer payload version accepted")
	}
	for name, data := range map[string]string{
		"version 0":       `{"seq":1,"type":"LotRenamed","v":0,"payload":{}}`,
		"no version":      `{"seq":1,"type":"LotRenamed","payload":{}}`,
		"negative":        `{"seq":1,"type":"LotRenamed","v":-1,"payload":{}}`,
		"null payload":    `{"seq":1,"type":"LotRenamed","v":1,"payload":null}`,
		"missing payload": `{"seq":1,"type":"LotRenamed","v":1}`,
	} {
		if err := json.Unmarshal([]byte(data), &e); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// Unknown fields from a newer binary are ignored (ADR-0010).
	if err := json.Unmarshal([]byte(`{"seq":1,"type":"LotRenamed","v":1,"payload":{"lotId":"l","from":"a","to":"b","extra":1},"future":true}`), &e); err != nil {
		t.Errorf("unknown fields rejected: %v", err)
	}
}

// TestEventJSONRoundTripPopulated covers the fields the harness-driven round trip leaves
// empty: returned and discarded ids, Position 0, OriginalAmount, a lot's catalogue title and checks.
func TestEventJSONRoundTripPopulated(t *testing.T) {
	orig := int64(500)
	locked := 2550
	paid := Bid{
		ID: "b-paid", ParticipantID: "v1", InboxID: "inbox-1", Amount: 700, OriginalAmount: &orig,
		Currency: "RUB", Source: SourceDonationAlerts, ExternalID: "ext-1", CreatedAt: t0, PlacedBy: "auto",
		SplitGroupID: "g1",
	}
	manual := Bid{ID: "b-manual", ParticipantID: "p", Amount: 10, Source: SourceManual, CreatedAt: t0, PlacedBy: "streamer-1"}
	lot := Lot{ID: "l1", Number: 3, Name: "Hades", Type: "games", ItemID: "Q1", Pinned: true, LockedBP: &locked,
		Links: []Link{{Kind: "steam", URL: "u"}}, Bids: []Bid{manual, paid}, Total: 710}
	zero := 0
	actor := Actor{Kind: ActorStreamer, ID: "streamer-1"}
	events := []Event{
		{Seq: 4, Type: EventLotDeleted, V: 1, At: t0, Actor: actor, Payload: LotDeleted{Lot: lot, Index: 2,
			ReturnedBidIDs: []string{"b-paid"}, DiscardedBidIDs: []string{"b-manual"}}},
		{Seq: 5, Type: EventLotRestored, V: 1, At: t0, Actor: actor, Causation: 4, Payload: LotRestored{Lot: lot, Index: 2}},
		{Seq: 6, Type: EventBidPlaced, V: 1, At: t0, Actor: actor, Causation: 3, Payload: BidPlaced{LotID: "l1", Bid: paid, Position: &zero}},
		{Seq: 7, Type: EventBidRemoved, V: 1, At: t0, Actor: actor, Payload: BidRemoved{LotID: "l1", Bid: paid, Index: 1}},
	}
	check := BidCheck{State: CheckDone, Run: 3, Recheck: true, Route: RouteReview, Score: 6, Override: 8, Item: &hades,
		Candidates: []CheckItem{hades, stray}, RulesHash: "h",
		Verdicts: []CheckVerdict{{RuleID: "r", Text: "No horror", Hard: true, Result: "fail", Estimate: true, Value: "dark"}}}
	events = append(events,
		Event{Seq: 8, Type: EventCheckStarted, V: 1, At: t0, Actor: actor, Payload: CheckStarted{InboxID: "inbox-1", From: &check, Item: &stray}},
		Event{Seq: 9, Type: EventBidChecked, V: 1, At: t0, Actor: actor, Payload: BidChecked{InboxID: "inbox-1", Check: check, RefundVersion: 2}},
		Event{Seq: 10, Type: EventCheckChanged, V: 1, At: t0, Actor: actor, Payload: CheckChanged{InboxID: "inbox-1", From: &check}},
	)
	for _, e := range events {
		data, err := json.Marshal(e)
		if err != nil {
			t.Fatalf("marshal %s: %v", e.Type, err)
		}
		var back Event
		if err := json.Unmarshal(data, &back); err != nil {
			t.Fatalf("unmarshal %s: %v\n%s", e.Type, err, data)
		}
		if !reflect.DeepEqual(e, back) {
			t.Errorf("%s round trip differs:\n got %+v\nwant %+v\n%s", e.Type, back, e, data)
		}
		if e.Type == EventBidPlaced && !strings.Contains(string(data), `"position":0`) {
			t.Errorf("Position 0 was dropped: %s", data)
		}
	}
}
