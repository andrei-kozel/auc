package dto

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"auc/backend/internal/auction"
)

func sampleLot() auction.Lot {
	orig := int64(5)
	return auction.Lot{
		ID: "lot-1", Number: 15, Name: "Silksong", Type: "games",
		Links: []auction.Link{{Kind: "steam", URL: "https://store.steampowered.com/app/1030300"}},
		Total: 1500,
		Bids: []auction.Bid{
			{ID: "bid-secret-1", ParticipantID: "p1", InboxID: "inbox-secret", Amount: 1000, OriginalAmount: &orig, Currency: "EUR",
				Source: auction.SourceDonationAlerts, ExternalID: "ext-secret", CreatedAt: time.Unix(0, 0), PlacedBy: "auto"},
			{ID: "bid-secret-2", ParticipantID: "p2", Amount: 500, Source: auction.SourceTwitch, ExternalID: "redemption-secret", PlacedBy: "auto"},
		},
	}
}

var names = NameMap{"p1": "viewer_one", "p2": "viewer_two"}

func marshal(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestPublicLotNeverLeaks is the field-level privacy test required by ADR-0011: whatever
// the settings, a public lot has no per-person amounts, messages, ids or source data.
func TestPublicLotNeverLeaks(t *testing.T) {
	for _, v := range []PublicView{
		{Names: names},
		{ShowTotals: true, ShowNicknames: true, Names: names},
	} {
		out := marshal(t, NewPublicLot(sampleLot(), v))
		for _, banned := range []string{"1000", `"500`, "EUR", "secret", "amount", "message", "currency", "externalId", "p1", "p2"} {
			if strings.Contains(out, banned) {
				t.Errorf("public lot (%+v) contains %q: %s", v, banned, out)
			}
		}
	}
}

func TestPublicLotSettings(t *testing.T) {
	hidden := NewPublicLot(sampleLot(), PublicView{Names: names})
	if hidden.Total != nil || hidden.Contributors != nil {
		t.Errorf("defaults expose total or nicknames: %+v", hidden)
	}
	shown := NewPublicLot(sampleLot(), PublicView{ShowTotals: true, ShowNicknames: true, Names: names})
	if shown.Total == nil || *shown.Total != 1500 {
		t.Errorf("total = %v, want 1500", shown.Total)
	}
	if strings.Join(shown.Contributors, ",") != "viewer_one,viewer_two" {
		t.Errorf("contributors = %v", shown.Contributors)
	}
}

func TestPrivilegedAmountsNeedPermission(t *testing.T) {
	without := marshal(t, NewLot(sampleLot(), 1500, PrivilegedView{Names: names}))
	for _, banned := range []string{`"amount"`, "originalAmount", "EUR", "inbox-secret", "ext-secret", "redemption-secret"} {
		if strings.Contains(without, banned) {
			t.Errorf("privileged lot without View amounts contains %q: %s", banned, without)
		}
	}
	with := NewLot(sampleLot(), 1500, PrivilegedView{ViewAmounts: true, Names: names})
	if with.Bids[0].Amount == nil || *with.Bids[0].Amount != 1000 || with.Bids[0].Currency != "EUR" {
		t.Errorf("amounts missing with View amounts: %+v", with.Bids[0])
	}
	if with.Total != 1500 {
		t.Errorf("total = %d", with.Total)
	}
}

func TestErasedParticipantIsAnonymous(t *testing.T) {
	lot := NewLot(sampleLot(), 1500, PrivilegedView{Names: NameMap{"p1": "viewer_one"}})
	if lot.Bids[1].Nickname != Anonymous {
		t.Errorf("unknown participant nickname = %q, want %q", lot.Bids[1].Nickname, Anonymous)
	}
}
