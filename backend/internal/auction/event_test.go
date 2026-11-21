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
		data, _ := json.Marshal(g.h.log)
		snap, _ := json.Marshal(g.h.state)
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
	// Unknown fields from a newer binary are ignored (ADR-0010).
	if err := json.Unmarshal([]byte(`{"seq":1,"type":"LotRenamed","v":1,"payload":{"lotId":"l","from":"a","to":"b","extra":1},"future":true}`), &e); err != nil {
		t.Errorf("unknown fields rejected: %v", err)
	}
}
