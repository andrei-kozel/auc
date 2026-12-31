package auction

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDecodeCommandKnowsEveryWireType(t *testing.T) {
	want := []string{
		CmdLotAdd, CmdLotRename, CmdLotDelete, CmdLotAddCost, CmdLotSetAmount, CmdLotPin, CmdLotLock,
		CmdLotMerge, CmdLotsClear, CmdLotsReplace, CmdBidRemove, CmdQueueAdd, CmdQueuePlace,
		CmdQueueCreateLot, CmdQueueSplit, CmdQueueDelete, CmdTimerStart, CmdTimerPause, CmdTimerReset,
		CmdTimerAdd, CmdTimerSet, CmdAuctionRename, CmdAuctionSetType, CmdAuctionEnd, CmdUndo,
		CmdWheelSpin, CmdWheelConfirm, CmdRollback, CmdAIChoose, CmdAIOverride, CmdAIRecheck,
		CmdWheelStart, CmdWheelCancel, CmdWheelExclude, CmdWheelSeal,
	}
	slices.Sort(want)
	if !slices.Equal(ClientCommandTypes, want) {
		t.Fatalf("ClientCommandTypes = %v\nwant %v", ClientCommandTypes, want)
	}
	for _, typ := range ClientCommandTypes {
		if _, required := reflect.Zero(decoders[typ].goType).Interface().(requiredKeys); required {
			if _, err := DecodeCommand(typ, json.RawMessage(`{}`)); CodeOf(err) != CodeInvalid {
				t.Errorf("%s: decode {} without its required keys: err = %v, want invalid", typ, err)
			}
			continue
		}
		if _, err := DecodeCommand(typ, json.RawMessage(`{}`)); err != nil {
			t.Errorf("%s: decode {}: %v", typ, err)
		}
	}
}

func TestDecodeCommand(t *testing.T) {
	cases := []struct {
		typ     string
		payload string
		want    Command
		code    Code
	}{
		{CmdLotAdd, `{"name":"Silksong","amount":100}`, AddLot{Name: "Silksong", Amount: 100}, ""},
		{CmdLotAdd, `{"name":"x"} `, AddLot{Name: "x"}, ""},
		{CmdLotsClear, ``, ClearLots{}, ""},
		{CmdTimerStart, `null`, StartTimer{}, ""},
		{CmdLotLock, `{"lotId":"l","lockedBp":2550}`, LockLot{LotID: "l", LockedBP: ptr(2550)}, ""},
		{CmdLotLock, `{"lotId":"l","lockedBp":null}`, LockLot{LotID: "l"}, ""},
		{CmdAuctionEnd, `{"winnerLotId":null}`, EndAuction{}, ""},
		{CmdAuctionEnd, `{"winnerLotId":"l1"}`, EndAuction{WinnerLotID: ptr("l1")}, ""},
		{CmdAuctionEnd, `{}`, nil, CodeInvalid},
		{CmdAuctionEnd, `null`, nil, CodeInvalid},
		{CmdAuctionEnd, ``, nil, CodeInvalid},
		{CmdAuctionEnd, `{"winnerLotID":null}`, nil, CodeInvalid},
		{CmdQueueSplit, `{"bidId":"b","parts":[{"lotId":"a","amount":1}]}`, SplitBid{BidID: "b", Parts: []SplitPart{{"a", 1}}}, ""},
		{CmdAIChoose, `{"bidId":"b","itemId":"Q1"}`, ChooseCheckItem{BidID: "b", ItemID: "Q1"}, ""},
		{CmdAIOverride, `{"bidId":"b","score":8}`, OverrideCheck{BidID: "b", Score: 8}, ""},
		{CmdAIRecheck, `{"bidId":"b"}`, RecheckBid{BidID: "b"}, ""},
		{CmdUndo, `{"seqs":[3,4]}`, Undo{Seqs: []int64{3, 4}}, ""},
		{CmdLotsReplace, `{"mode":"append","reason":"import","lots":[{"name":"A","amount":5,"lockedBp":100}]}`,
			ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonImport, Lots: []SavedLot{{Name: "A", Amount: 5, LockedBP: ptr(100)}}}, ""},

		{"lot.nope", `{}`, nil, CodeUnknownCommand},
		{"restoreLot", `{}`, nil, CodeUnknownCommand},
		{"expireTimer", `{}`, nil, CodeUnknownCommand},
		{"placeBidAt", `{}`, nil, CodeUnknownCommand},
		{"AddLot", `{}`, nil, CodeUnknownCommand},
		{CmdLotAdd, `{"name":"x","lotType":"games"}`, nil, CodeInvalid},                   // removed from the wire
		{CmdLotAddCost, `{"lotId":"l","amount":1,"participantId":"p"}`, nil, CodeInvalid}, // removed
		{CmdQueueAdd, `{"nickname":"n","message":"","amount":1,"ParticipantID":"p"}`, nil, CodeInvalid},
		{CmdLotAdd, `{"name":1}`, nil, CodeInvalid},
		{CmdLotAdd, `{"name":"x"}{"name":"y"}`, nil, CodeInvalid},
		{CmdLotAdd, `[1]`, nil, CodeInvalid},
		{CmdLotAdd, `{"name":`, nil, CodeInvalid},
		// M1 review M3: lockedBp is required (null unlocks), and keys match exactly.
		{CmdLotLock, `{"lotId":"l"}`, nil, CodeInvalid},
		{CmdLotLock, `{}`, nil, CodeInvalid},
		{CmdLotLock, ``, nil, CodeInvalid},
		{CmdLotLock, `{"lotId":"l","lockedBP":2550}`, nil, CodeInvalid},
		{CmdLotLock, `{"lotId":"l","lockedBp":null,"LockedBp":2550}`, nil, CodeInvalid},
		{CmdLotAdd, `{"Name":"x"}`, nil, CodeInvalid},
		// Fix review: a missing value must not mean zero or false.
		{CmdLotSetAmount, `{"lotId":"l"}`, nil, CodeInvalid},
		{CmdLotSetAmount, `{"lotId":"l","amount":0}`, SetLotAmount{LotID: "l"}, ""},
		{CmdTimerSet, `{}`, nil, CodeInvalid},
		{CmdTimerSet, `null`, nil, CodeInvalid},
		{CmdTimerSet, `{"remainingMs":0}`, SetTime{}, ""},
		{CmdLotPin, `{"lotId":"l"}`, nil, CodeInvalid},
		{CmdLotPin, `{"lotId":"l","pinned":false}`, PinLot{LotID: "l"}, ""},
		// M4: rollback names both seqs; the input is bound by the engine, never decoded.
		{CmdRollback, `{"toSeq":3,"seenSeq":9}`, Rollback{ToSeq: 3, SeenSeq: 9}, ""},
		{CmdRollback, `{"toSeq":3}`, nil, CodeInvalid},
		{CmdRollback, `{"seenSeq":9}`, nil, CodeInvalid},
		{CmdRollback, `{"toSeq":3,"seenSeq":9,"in":{}}`, nil, CodeInvalid},
	}
	for _, c := range cases {
		t.Run(c.typ+" "+c.payload, func(t *testing.T) {
			got, err := DecodeCommand(c.typ, json.RawMessage(c.payload))
			if CodeOf(err) != c.code {
				t.Fatalf("code = %q (err %v), want %q", CodeOf(err), err, c.code)
			}
			if c.code == "" && !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %#v, want %#v", got, c.want)
			}
		})
	}
}

// TestDecodeErrorsNameWireFields covers M1 review L19: decode errors reach clients as the
// message of a 400, so they name wire fields and JSON kinds, never Go structs or types.
func TestDecodeErrorsNameWireFields(t *testing.T) {
	cases := []struct{ typ, payload, want string }{
		{CmdLotAdd, `{"name":1}`, `"name" must not be a JSON number`},
		{CmdLotsReplace, `{"lots":[{"name":"a","amount":"x"}]}`, `"lots.0.amount" must not be a JSON string`},
		{CmdLotAdd, `[1]`, "payload must be a JSON object"},
		{CmdLotAdd, `{"name":`, "payload is not valid JSON"},
		{CmdLotAdd, `{"name" "x"}`, "payload is not valid JSON"},
		{CmdLotAdd, `{"nope":1}`, `unknown field "nope"`},
		{CmdLotAdd, `{"NAME":"x"}`, `unknown field "NAME"`},
		{CmdLotLock, `{"lotId":"l"}`, `"lockedBp" is required`},
	}
	for _, c := range cases {
		_, err := DecodeCommand(c.typ, json.RawMessage(c.payload))
		var de *Error
		if !errors.As(err, &de) || de.Code != CodeInvalid || !strings.Contains(de.Msg, c.want) {
			t.Errorf("%s %s: err = %v, want invalid containing %q", c.typ, c.payload, err, c.want)
			continue
		}
		for _, leak := range []string{"Go ", "auction.", "int64", "struct", "LockLot", "AddLot", "ReplaceLots"} {
			if strings.Contains(de.Msg, leak) {
				t.Errorf("%s %s: message %q leaks %q", c.typ, c.payload, de.Msg, leak)
			}
		}
	}
	// Forbidden names the wire command and the missing permissions, not a Go type or bit mask.
	h := newHarness(t)
	_, err := h.try(Actor{Kind: ActorModerator, ID: "m", Permissions: PermEditLots}, AddLot{Name: "x", Amount: 5})
	if de, ok := err.(*Error); !ok || de.Code != CodeForbidden || de.Msg != "lot.add needs the permissions changeAmounts" {
		t.Errorf("forbidden: err = %v", err)
	}
}

func TestCreate(t *testing.T) {
	ctx := DecideContext{Now: t0.Add(1500 * time.Nanosecond), Actor: streamer, Rules: TimerRules{InitialMs: 90_000}}
	ev, err := Create(CreateParams{ID: "a", StreamerID: "s", Name: "  Friday  ", Type: "custom:board-games", TypeLabel: " Board games "}, ctx)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Apply(Auction{}, ev)
	if err != nil {
		t.Fatal(err)
	}
	if err := Check(s); err != nil {
		t.Fatal(err)
	}
	want := Auction{
		ID: "a", StreamerID: "s", Name: "Friday", Type: "custom:board-games", TypeLabel: "Board games",
		Status: StatusLive, Seq: 1, CreatedAt: t0.Add(time.Microsecond), NextLotNumber: 1,
		Timer: Timer{State: TimerStopped, RemainingMs: 90_000}, Lots: []Lot{}, Pending: []Bid{},
	}
	if !reflect.DeepEqual(s, want) {
		t.Fatalf("state = %+v\nwant %+v", s, want)
	}
	if ev.Seq != 1 || ev.Actor != streamer.recorded() || IsFinal(ev.Type) {
		t.Fatalf("event envelope = %+v", ev)
	}
	if got := refStrings(ev.Touches()); !slices.Equal(got, []string{"auction:", "timer:"}) {
		t.Fatalf("touches = %v", got)
	}
}

func TestCreateRejects(t *testing.T) {
	ctx := DecideContext{Now: t0, Actor: streamer}
	cases := map[string]CreateParams{
		"no id":                 {StreamerID: "s", Name: "n", Type: "games"},
		"no name":               {ID: "a", StreamerID: "s", Name: "  ", Type: "games"},
		"long name":             {ID: "a", StreamerID: "s", Name: strings.Repeat("я", 101), Type: "games"},
		"unknown type":          {ID: "a", StreamerID: "s", Name: "n", Type: "music"},
		"label on built-in":     {ID: "a", StreamerID: "s", Name: "n", Type: "games", TypeLabel: "G"},
		"custom without label":  {ID: "a", StreamerID: "s", Name: "n", Type: "custom:x"},
		"custom bad id":         {ID: "a", StreamerID: "s", Name: "n", Type: "custom:Board", TypeLabel: "B"},
		"custom id too long":    {ID: "a", StreamerID: "s", Name: "n", Type: "custom:" + strings.Repeat("a", 41), TypeLabel: "B"},
		"custom label too long": {ID: "a", StreamerID: "s", Name: "n", Type: "custom:x", TypeLabel: strings.Repeat("b", 41)},
	}
	for name, p := range cases {
		if _, err := Create(p, ctx); CodeOf(err) != CodeInvalid {
			t.Errorf("%s: err = %v, want invalid", name, err)
		}
	}
}

func TestEntityRefString(t *testing.T) {
	for ref, want := range map[EntityRef]string{
		lotRef("l1"): "lot:l1", bidRef("b1"): "bid:b1", timerRef: "timer:", auctionRef: "auction:",
	} {
		if ref.String() != want {
			t.Errorf("%#v.String() = %q, want %q", ref, ref.String(), want)
		}
	}
}

func TestLimitErrorCarriesLimit(t *testing.T) {
	err := limitError(LimitLots, "x")
	var de *Error
	if !errors.As(err, &de) || de.Code != CodeLimit || de.Limit != LimitLots {
		t.Fatalf("err = %#v", err)
	}
}

func refStrings(refs []EntityRef) []string {
	out := make([]string, len(refs))
	for i, r := range refs {
		out[i] = r.String()
	}
	return out
}
