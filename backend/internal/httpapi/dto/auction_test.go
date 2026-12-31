package dto

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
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
// the settings, a public lot has no per-person amounts, messages, ids or source data. It
// checks the exact key set, so a new field fails here until it is reviewed.
func TestPublicLotNeverLeaks(t *testing.T) {
	for _, c := range []struct {
		view PublicView
		keys []string
	}{
		{PublicView{Names: names}, []string{"links", "name", "number", "type"}},
		{PublicView{ShowTotals: true, ShowNicknames: true, Names: names}, []string{"contributors", "links", "name", "number", "total", "type"}},
	} {
		out := marshal(t, NewPublicLot(sampleLot(), c.view))
		var obj map[string]json.RawMessage
		if err := json.Unmarshal([]byte(out), &obj); err != nil {
			t.Fatal(err)
		}
		if got := slices.Sorted(maps.Keys(obj)); !slices.Equal(got, c.keys) {
			t.Errorf("public lot (%+v) keys = %v, want %v: %s", c.view, got, c.keys, out)
		}
		var links []map[string]json.RawMessage
		if err := json.Unmarshal(obj["links"], &links); err != nil {
			t.Fatal(err)
		}
		for _, l := range links {
			if got := slices.Sorted(maps.Keys(l)); !slices.Equal(got, []string{"kind", "url"}) {
				t.Errorf("link keys = %v", got)
			}
		}
		// The only numbers are number and total (checked by the key set and below); no ids,
		// currencies or source data may hide in the string values either.
		if string(obj["number"]) != "15" {
			t.Errorf("number = %s", obj["number"])
		}
		for _, banned := range []string{"EUR", "secret", "p1", "p2"} {
			if strings.Contains(out, banned) {
				t.Errorf("public lot (%+v) contains %q: %s", c.view, banned, out)
			}
		}
		if c.view.ShowTotals && string(obj["total"]) != "1500" {
			t.Errorf("total = %s, want 1500", obj["total"])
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
	for _, banned := range []string{`"amount"`, "originalAmount", "EUR", "ext-secret", "redemption-secret"} {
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

// TestDTOFieldAllowlists pins every JSON field of the client-facing auction DTOs. A new
// field fails this test until someone adds it here, which is the moment to check that it
// carries no viewer data the audience must not see (ADR-0011, ADR-0013).
func TestDTOFieldAllowlists(t *testing.T) {
	cases := map[string]struct {
		v    any
		want string
	}{
		// redemptionId (M3) is the inbox id, the same as the bid id or split group id; it lets
		// the client compute which bids a removal takes out (m3-design §7.2).
		"Bid": {Bid{}, "id participantId nickname message amount originalAmount currency source fromQueue createdAt placedBy splitGroupId redemptionId staff check"},
		// The AI check (M6): catalogue titles, the streamer's rules and scores; no viewer data.
		"BidCheck":     {BidCheck{}, "state reason route score override item candidates verdicts rulesHash guess"},
		"CheckGuess":   {CheckGuess{}, "title type year"},
		"CheckItem":    {CheckItem{}, "id title type year links exclusive"},
		"CheckVerdict": {CheckVerdict{}, "ruleId text hard result estimate value"},
		"LotHeader":    {LotHeader{}, "id number name type links exclusive pinned lockedBp total effective"},
		"Lot":          {Lot{}, "LotHeader bids"},
		// viewer and team (M4): the receiving user's own role and permissions, and the names
		// of the streamer and the active moderators; no viewer data.
		"AuctionState": {AuctionState{}, "seq auction timer lots pending limits spin game seal wheelOut viewer team hidden"},
		"Viewer":       {Viewer{}, "role permissions"},
		"TeamMember":   {TeamMember{}, "userId name role"},
		"AuctionMeta":  {AuctionMeta{}, "id name type typeLabel status createdAt endedAt winner"},
		"Winner":       {Winner{}, "lotId lotName total effective method poolTotal atOrBelow spinSeq"},
		"Timer":        {Timer{}, "state endsAtMs remainingMs runMs runningSinceMs"},
		"LiveEvent":    {LiveEvent{}, "seq type at actor causation ops"},
		"EventActor":   {EventActor{}, "kind id"},
		"Op":           {Op{}, "op auction timer lot header lotId lotIds where index bid bidId check names state spin current game round seal"},
		// Spins carry lot names and weights (auction wheel) or the streamer's own list
		// (own wheel); never bids, participants or messages.
		"Spin": {Spin{}, "id seq slots segments total stopPos winnerIndex atOrBelow prevStopPos prevTotal startAtMs durationMs dividing current game round seal"},
		// A game never says which lot a dropout drew first, and a seal has its seed only once
		// the result is out (m7-wheels-design §3, §4). Tickets are public: lot numbers and
		// weights, names only as on the public page.
		"WheelGame":      {WheelGame{}, "id format group slots total left out opened round rounds current seal"},
		"WheelRound":     {WheelRound{}, "left out round"},
		"Seal":           {Seal{}, "id n hash seed"},
		"WheelTicket":    {WheelTicket{}, "id n state hash seed createdAt draw tickets handle auction"},
		"TicketDraw":     {TicketDraw{}, "format group show slots out winner drawn"},
		"TicketSlot":     {TicketSlot{}, "key number name weight"},
		"TicketRef":      {TicketRef{}, "id n state"},
		"WheelSlot":      {WheelSlot{}, "key name weight"},
		"WheelSegment":   {WheelSegment{}, "slot piece from len"},
		"OwnWheel":       {OwnWheel{}, "version items spin game expiresAt"},
		"OwnWheelWrite":  {OwnWheelWrite{}, "version items"},
		"OwnSpinRequest": {OwnSpinRequest{}, "version clientSpinId game start"},
		"WheelSettings":  {WheelSettings{}, "duration dividing centerImage format group show roundMs autoNext hideOut verifiable"},
		"CenterImage":    {CenterImage{}, "kind builtin url"},
		"PublicLot":      {PublicLot{}, "number name nameHidden type links exclusive total contributors chanceBp"},
		"SaveSummary":    {SaveSummary{}, "id kind name auctionType typeLabel lotCount total createdAt updatedAt"},
		// M3, account audience (the streamer only).
		"BidsSettings":       {BidsSettings{}, "autoAdd nameFrom"},
		"Integration":        {Integration{}, "provider connected status errorCode login listening version unsettled connectedAt"},
		"TwitchReward":       {TwitchReward{}, "cost color title state errorCode enabled paused"},
		"Redemption":         {Redemption{}, "id source nickname message amount receivedAt state reason auctionId auctionName status wanted statusError"},
		"SettleGroupSummary": {SettleGroupSummary{}, "group count amount topNickname topAmount"},
		// M4 moderators (m4-design §7.2): account audience of the streamer, or the invited or
		// moderating user's; never tokens.
		"Moderator":     {Moderator{}, "id userId name status source preset permissions version expiresAt blocked"},
		"Invite":        {Invite{}, "id preset permissions createdAt expiresAt state usedBy"},
		"InvitePreview": {InvitePreview{}, "streamerHandle streamerName preset permissions expiresAt"},
		"Moderating":    {Moderating{}, "streamerId streamerHandle streamerName preset permissions liveAuction display"},
		"DisplayView":   {DisplayView{}, "hideAmounts showChances pinning"},
		// The log (M4-04): names are joined from people/lots; bid amounts in changes are
		// masked per audience by the handler.
		"EventLog":        {EventLog{}, "items nextBefore people lots"},
		"LogEntry":        {LogEntry{}, "seq cmdSeq type category at actor causation changes undoable undoneBy rolledBackBy"},
		"LogLot":          {LogLot{}, "number name"},
		"RollbackPreview": {RollbackPreview{}, "toSeq seenSeq lotsRestored lotsRemoved lotsChanged manualBidsRestored manualBidsRemoved requeued keptRemoved metaChanged queueChanged people blocked"},
	}
	for name, c := range cases {
		typ := reflect.TypeOf(c.v)
		var got []string
		for f := range typ.Fields() {
			tag, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if tag == "" {
				tag = f.Name
			}
			got = append(got, tag)
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s fields = %q, want %q", name, strings.Join(got, " "), c.want)
		}
	}
}

// TestLiveDTOsCarryNoSourceSecrets: external ids and catalogue ids never reach a privileged lot
// or bid, with or without View amounts. The inbox id is shown only as redemptionId (M3).
func TestLiveDTOsCarryNoSourceSecrets(t *testing.T) {
	lot := sampleLot()
	lot.ItemID = "item-secret"
	for _, v := range []PrivilegedView{{Names: names}, {ViewAmounts: true, Names: names}} {
		out := marshal(t, LiveEvent{Ops: []Op{{Op: OpLotAdd, Lot: ptr(NewLot(lot, 1500, v))}}})
		for _, banned := range []string{"ext-secret", "redemption-secret", "item-secret", "itemId", "inboxId", "externalId"} {
			if strings.Contains(out, banned) {
				t.Errorf("live event (%+v) contains %q: %s", v.ViewAmounts, banned, out)
			}
		}
		if !strings.Contains(out, `"redemptionId":"inbox-secret"`) || strings.Count(out, "redemptionId") != 1 {
			t.Errorf("live event (%+v): redemptionId only on the paid bid: %s", v.ViewAmounts, out)
		}
	}
}

func ptr[T any](v T) *T { return &v }

func TestNilNamesAreAnonymous(t *testing.T) {
	lot := NewLot(sampleLot(), 1500, PrivilegedView{})
	for _, b := range lot.Bids {
		if b.Nickname != Anonymous {
			t.Errorf("nickname with nil Names = %q, want %q", b.Nickname, Anonymous)
		}
	}
	pub := NewPublicLot(sampleLot(), PublicView{ShowNicknames: true})
	if !slices.Equal(pub.Contributors, []string{Anonymous}) {
		t.Errorf("contributors with nil Names = %v, want [%s]", pub.Contributors, Anonymous)
	}
}

func TestBuildersDoNotAliasDomainState(t *testing.T) {
	src := sampleLot()
	bp := 2500
	src.LockedBP = &bp
	lot := NewLot(src, 1500, PrivilegedView{ViewAmounts: true, Names: names})
	*src.LockedBP = 9999
	*src.Bids[0].OriginalAmount = 99
	if lot.LockedBP == nil || *lot.LockedBP != 2500 {
		t.Errorf("LockedBP follows the domain value: %v", lot.LockedBP)
	}
	if lot.Bids[0].OriginalAmount == nil || *lot.Bids[0].OriginalAmount != 5 {
		t.Errorf("OriginalAmount follows the domain value: %v", lot.Bids[0].OriginalAmount)
	}
}

func TestNewSpinKeepsTheDomainSlots(t *testing.T) {
	at := time.Date(2026, 11, 21, 12, 0, 0, 500_000_000, time.UTC)
	auc := auction.Spin{ID: "s1", Seq: 9, Total: 30, Ticket: 25, WinnerIndex: 1, AtOrBelow: 30, Dividing: 1, StartAt: at, DurationMs: 5000,
		Slots: []auction.WheelSlot{{Key: "lot-a", Weight: 10}, {Key: "lot-b", Weight: 20}}}
	got := NewSpin(auc, true)
	if got.Slots[0].Key != "lot-a" || got.Slots[0].Name != "" || got.Seq != 9 || !got.Current || got.StartAtMs != at.UnixMilli() {
		t.Fatalf("auction spin = %+v", got)
	}
	if js := marshal(t, got.Slots[0]); js != `{"key":"lot-a","weight":10}` {
		t.Fatalf("auction slot JSON = %s (no names on the auction wheel)", js)
	}
	if got.Segments == nil || len(got.Segments) != len(auc.Segments()) || got.StopPos != auc.StopPos() {
		t.Fatalf("layout = %+v stop %d, want %+v stop %d", got.Segments, got.StopPos, auc.Segments(), auc.StopPos())
	}
	own := auction.Spin{ID: "s2", Total: 3, Ticket: 0, Dividing: 1, StartAt: at, DurationMs: 5000,
		Slots: []auction.WheelSlot{{Name: "Alice", Weight: 3}}}
	if o := NewSpin(own, false); o.Slots[0].Name != "Alice" || o.Slots[0].Key != "" || o.Current {
		t.Fatalf("own spin = %+v", o)
	}
}
