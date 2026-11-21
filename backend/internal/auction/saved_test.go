package auction

import (
	"reflect"
	"strings"
	"testing"
)

func TestCleanTextIsTheNameRule(t *testing.T) {
	got, err := CleanText("save name", "  Friday run  ", MaxAuctionNameLength)
	if err != nil || got != "Friday run" {
		t.Fatalf("CleanText = %q, %v", got, err)
	}
	for _, bad := range []string{
		"", "   ", "a\x00b", "a\x01b", "a\u0085b", "a\nb", "a‮b", "a⁦b", "​‍",
		"\xff", strings.Repeat("x", MaxAuctionNameLength+1),
	} {
		if _, err := CleanText("save name", bad, MaxAuctionNameLength); CodeOf(err) != CodeInvalid ||
			!strings.Contains(err.Error(), "save name") {
			t.Errorf("CleanText(%q) err = %v, want invalid naming the field", bad, err)
		}
	}
}

func TestValidateSavedLots(t *testing.T) {
	in := []SavedLot{
		{Name: " Hades ", Amount: 500, Type: "custom:x", Pinned: true, LockedBP: ptr(2500),
			Links: []Link{{Kind: "steam", URL: "https://store.steampowered.com/app/1145360"}}},
		{Name: "Celeste"},
	}
	out, err := ValidateSavedLots(in, Entitlements{})
	if err != nil {
		t.Fatal(err)
	}
	want := []SavedLot{
		{Name: "Hades", Amount: 500, Type: "custom:x", Pinned: true, LockedBP: ptr(2500),
			Links: []Link{{Kind: "steam", URL: "https://store.steampowered.com/app/1145360"}}},
		{Name: "Celeste"},
	}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("out = %+v, want %+v", out, want)
	}
	if out[0].LockedBP == in[0].LockedBP || &out[0].Links[0] == &in[0].Links[0] {
		t.Fatal("ValidateSavedLots must return copies, not alias the input")
	}

	// The amount bound is MaxBids × MaxBidAmount, not MaxBidAmount (review H7.4): a saved big
	// lot loads as several manual bids.
	big := []SavedLot{{Name: "Big", Amount: 3*MaxBidAmount + 1}}
	if _, err := ValidateSavedLots(big, Entitlements{MaxBids: 4}); err != nil {
		t.Fatalf("a lot of 4 bids under a cap of 4: %v", err)
	}

	cases := []struct {
		name  string
		lots  []SavedLot
		ent   Entitlements
		code  Code
		limit string
		msg   string
	}{
		{"empty", nil, Entitlements{}, CodeInvalid, "", "no lots"},
		{"too many lots", []SavedLot{{Name: "a"}, {Name: "b"}, {Name: "c"}}, Entitlements{MaxLots: 2}, CodeLimit, LimitLots, ""},
		{"bad name", []SavedLot{{Name: "ok"}, {Name: "a\x00b"}}, Entitlements{}, CodeInvalid, "", "lot 2: lot name"},
		{"bidi name", []SavedLot{{Name: "a‮b"}}, Entitlements{}, CodeInvalid, "", "lot 1:"},
		{"negative amount", []SavedLot{{Name: "a", Amount: -1}}, Entitlements{}, CodeInvalid, "", "lot 1: amount"},
		{"amount above the lot bound", []SavedLot{{Name: "a", Amount: 2*MaxBidAmount + 1}}, Entitlements{MaxBids: 2}, CodeInvalid, "", "lot 1: amount"},
		{"bad lock", []SavedLot{{Name: "a", LockedBP: ptr(MaxBP)}}, Entitlements{}, CodeInvalid, "", "lot 1: lockedBp"},
		{"lock sum", []SavedLot{{Name: "a", LockedBP: ptr(6000)}, {Name: "b", LockedBP: ptr(4000)}}, Entitlements{}, CodeInvalid, "", "below 100"},
		{"bad link", []SavedLot{{Name: "a", Links: []Link{{Kind: "x", URL: "javascript:alert(1)"}}}}, Entitlements{}, CodeInvalid, "", "lot 1: link 1"},
		{"bid cap", []SavedLot{{Name: "a", Amount: MaxBidAmount + 1}, {Name: "b", Amount: 1}}, Entitlements{MaxBids: 2}, CodeLimit, LimitBids, ""},
	}
	for _, c := range cases {
		_, err := ValidateSavedLots(c.lots, c.ent)
		de, ok := err.(*Error)
		if !ok || de.Code != c.code || de.Limit != c.limit || !strings.Contains(de.Msg, c.msg) {
			t.Errorf("%s: err = %#v, want %s/%q containing %q", c.name, err, c.code, c.limit, c.msg)
		}
	}
}

// TestValidateSavedLotsMatchesLoad keeps the saves check and lots.replace from drifting: a
// table passes ValidateSavedLots exactly when loading it into an empty auction succeeds, with
// the same code (and the same message for a bad lot), and the loaded lots carry the cleaned values.
func TestValidateSavedLotsMatchesLoad(t *testing.T) {
	tables := [][]SavedLot{
		{{Name: " x ", Amount: 7, Links: []Link{{Kind: "tmdb", URL: "https://www.themoviedb.org/movie/1"}}}},
		{{Name: "a", Amount: MaxBidAmount + 1}, {Name: "b", Amount: MaxBidAmount}},
		{{Name: "a", LockedBP: ptr(9999)}},
		{{Name: "a", LockedBP: ptr(5000)}, {Name: "b", LockedBP: ptr(5000)}},
		{{Name: "​"}},
		{{Name: "a", Amount: 3 * MaxBidAmount}},
		{{Name: "a"}, {Name: "b"}, {Name: "c"}},
		{},
	}
	ent := Entitlements{MaxBids: 3, MaxLots: 2}
	for i, table := range tables {
		h := newHarness(t)
		ctx := h.ctx(streamer)
		ctx.Entitlements = ent
		events, loadErr := Decide(h.state, ReplaceLots{Mode: ReplaceModeReplace, Reason: ReplaceReasonLoad, Lots: table}, ctx)
		out, err := ValidateSavedLots(table, ent)
		if sameRejection(err, loadErr) != nil {
			t.Errorf("table %d: ValidateSavedLots err = %v, load err = %v", i, err, loadErr)
			continue
		}
		if err != nil {
			continue
		}
		added := events[0].Payload.(LotsReplaced).Added
		for j, l := range added {
			if l.Name != out[j].Name || l.Total != out[j].Amount || !reflect.DeepEqual(l.Links, out[j].Links) {
				t.Errorf("table %d lot %d: loaded %+v, validated %+v", i, j, l, out[j])
			}
		}
	}
}

// sameRejection compares two results of validation: both nil, or the same code and limit, and
// the same message unless it is about a cap (whose wording names the table or the auction).
func sameRejection(a, b error) error {
	if (a == nil) != (b == nil) {
		return errorf(CodeConflict, "one is nil")
	}
	if a == nil {
		return nil
	}
	ea, oka := a.(*Error)
	eb, okb := b.(*Error)
	if !oka || !okb || ea.Code != eb.Code || ea.Limit != eb.Limit || (ea.Code != CodeLimit && ea.Msg != eb.Msg) {
		return errorf(CodeConflict, "differ")
	}
	return nil
}
