package auction

import (
	"strings"
	"testing"
)

func TestRenameAuction(t *testing.T) {
	h := newHarness(t)
	ev := h.do(streamer, RenameAuction{Name: "  Friday games "})
	if p := ev[0].Payload.(AuctionRenamed); p.From != "Test" || p.To != "Friday games" || h.state.Name != "Friday games" {
		t.Fatalf("rename = %+v, state %q", p, h.state.Name)
	}
	if ev := h.do(streamer, RenameAuction{Name: "Friday games"}); len(ev) != 0 {
		t.Fatal("same name produced events")
	}
	for _, bad := range []string{"", "   ", strings.Repeat("я", MaxAuctionNameLength+1)} {
		if _, err := h.try(streamer, RenameAuction{Name: bad}); CodeOf(err) != CodeInvalid {
			t.Errorf("name %q: err = %v", bad, err)
		}
	}
	if _, err := h.undo(streamer, ev[0].Seq); err != nil || h.state.Name != "Test" {
		t.Fatalf("undo rename: %v, name %q", err, h.state.Name)
	}
	if !SummaryOf(h.state).Equal(Summary{ID: "auc-1", StreamerID: "streamer-1", Name: "Test", Type: "games", Status: StatusLive, CreatedAt: t0}) {
		t.Fatalf("summary = %+v", SummaryOf(h.state))
	}
}

func TestSetAuctionType(t *testing.T) {
	h := newHarness(t)
	h.addLot("Old", 0)
	ev := h.do(streamer, SetAuctionType{Type: "custom:board-games", TypeLabel: " Board games "})
	p := ev[0].Payload.(AuctionTypeChanged)
	if p.From != (AuctionType{Type: "games"}) || p.To != (AuctionType{Type: "custom:board-games", TypeLabel: "Board games"}) {
		t.Fatalf("payload = %+v", p)
	}
	h.addLot("New", 0)
	if h.lotByName("Old").Type != "games" || h.lotByName("New").Type != "custom:board-games" {
		t.Fatal("lots must keep their type; new lots inherit the auction type")
	}
	if ev := h.do(streamer, SetAuctionType{Type: "custom:board-games", TypeLabel: "Board games"}); len(ev) != 0 {
		t.Fatal("same type produced events")
	}
	h.do(streamer, SetAuctionType{Type: "custom:board-games", TypeLabel: "Tabletop"}) // label change only
	if h.state.TypeLabel != "Tabletop" {
		t.Fatalf("label = %q", h.state.TypeLabel)
	}
	h.do(streamer, SetAuctionType{Type: "anime"})
	if h.state.Type != "anime" || h.state.TypeLabel != "" {
		t.Fatalf("type = %q/%q", h.state.Type, h.state.TypeLabel)
	}
	for _, c := range []SetAuctionType{{Type: "music"}, {Type: "games", TypeLabel: "x"}, {Type: "custom:x"}, {Type: "custom:"}, {Type: "custom:A", TypeLabel: "A"}} {
		if _, err := h.try(streamer, c); CodeOf(err) != CodeInvalid {
			t.Errorf("%+v: err = %v, want invalid", c, err)
		}
	}
	if ValidateType("games", "") != nil || ValidateType("custom:x", "X") != nil || ValidateType("custom:x", "") == nil {
		t.Fatal("ValidateType")
	}
	moderator := Actor{Kind: ActorModerator, ID: "m", Permissions: AllPermissions &^ PermEditSettings}
	if _, err := h.try(moderator, RenameAuction{Name: "x"}); CodeOf(err) != CodeForbidden {
		t.Fatalf("rename without EditSettings: err = %v", err)
	}
}
