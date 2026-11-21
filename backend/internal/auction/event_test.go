package auction

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestEventJSONRoundTrip(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddLot{Name: "A", Amount: 10, ParticipantID: "p"})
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
	h := newHarness(t)
	h.do(streamer, AddLot{Name: "A", Amount: 10, ParticipantID: "p-123"})
	data, _ := json.Marshal(h.log)
	for _, banned := range []string{"nickname", "message", "permissions"} {
		if strings.Contains(strings.ToLower(string(data)), banned) {
			t.Errorf("event JSON contains %q: %s", banned, data)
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
