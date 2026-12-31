package auction

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"testing"
	"time"
)

// TestPresetVectors keeps testdata/presets.json, which the frontend's presets.ts is tested
// against, in step with Presets: the wire names of each preset in bit order. Rewrite it with
//
//	go test ./internal/auction -run TestPresetVectors -update
func TestPresetVectors(t *testing.T) {
	const path = "testdata/presets.json"
	got := map[string][]string{}
	for preset, perms := range Presets {
		got[string(preset)] = perms.Names()
	}
	data, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	if *updateVectors {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	have, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (generate it with -update)", err)
	}
	if !bytes.Equal(have, data) {
		t.Errorf("%s is out of date; run go test ./internal/auction -run TestPresetVectors -update", path)
	}
}

// permVariant is one way to send a wire command, on a board built for it, and the
// permissions m4-design §3.1 says it needs.
type permVariant struct {
	name  string
	paid  bool // on paidBoard (paid bids in lots A, B, C and the queue); otherwise permBoard
	cmd   func(h *harness) Command
	need  Permission
	fails Code // what the command answers with every permission, "" = ok
}

// permBoard is a plain board: lots A (100) and B (10), no queue, timer stopped.
func permBoard(t *testing.T) *harness {
	h := newHarness(t)
	h.addLot("A", 100)
	h.addLot("B", 10)
	return h
}

func queued(h *harness) string {
	h.do(streamer, AddPendingBid{Nickname: "q", Amount: 40})
	return h.state.Pending[len(h.state.Pending)-1].ID
}

// checkedBid queues a paid bid whose AI check is done and for a person to review.
func checkedBid(h *harness) string {
	h.intake = IntakeRules{AI: AIIntake{On: true}}
	h.finish("in-1", h.receiveChecked("in-1", "хадес"), result(RouteReview, 5, hades))
	return "in-1"
}

// permissionTable is §3.1 per wire command. TestPermissionsTable fails when a wire command
// has no row.
func permissionTable() map[string][]permVariant {
	id := func(h *harness, name string) string { return h.lotByName(name).ID }
	paidVariants := func(base string, need Permission, cmd func(h *harness, c PaidChoice) Command) []permVariant {
		return []permVariant{
			{name: base + " paid refund", paid: true, cmd: func(h *harness) Command { return cmd(h, PaidRefund) }, need: need | PermRefunds},
			{name: base + " paid accept", paid: true, cmd: func(h *harness) Command { return cmd(h, PaidAccept) }, need: need | PermRefunds}, // PD-5
		}
	}
	replaceLoad := func(c PaidChoice) ReplaceLots {
		return ReplaceLots{Mode: ReplaceModeReplace, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "S", Amount: 5}}, PaidBids: c}
	}
	return map[string][]permVariant{
		CmdLotAdd: {
			{name: "no amount", cmd: func(*harness) Command { return AddLot{Name: "x"} }, need: PermEditLots},
			{name: "amount", cmd: func(*harness) Command { return AddLot{Name: "x", Amount: 5} }, need: PermEditLots | PermChangeAmounts},
		},
		CmdLotRename: {{cmd: func(h *harness) Command { return RenameLot{LotID: id(h, "A"), Name: "y"} }, need: PermEditLots}},
		CmdLotPin:    {{cmd: func(h *harness) Command { return PinLot{LotID: id(h, "A"), Pinned: true} }, need: PermEditLots}},
		CmdLotDelete: append([]permVariant{
			{name: "manual", cmd: func(h *harness) Command { return DeleteLot{LotID: id(h, "B")} }, need: PermDelete},
		}, paidVariants("", PermDelete, func(h *harness, c PaidChoice) Command { return DeleteLot{LotID: id(h, "A"), PaidBids: c} })...),
		CmdLotAddCost:   {{cmd: func(h *harness) Command { return AddCost{LotID: id(h, "A"), Amount: 5} }, need: PermChangeAmounts}},
		CmdLotSetAmount: {{cmd: func(h *harness) Command { return SetLotAmount{LotID: id(h, "A"), Amount: 50} }, need: PermChangeAmounts}},
		CmdLotLock: {{cmd: func(h *harness) Command {
			return LockLot{LotID: id(h, "A"), LockedBP: ptr(1000)}
		}, need: PermChangeAmounts}},
		CmdLotMerge: {{cmd: func(h *harness) Command {
			return MergeLots{TargetLotID: id(h, "A"), SourceLotIDs: []string{id(h, "B")}}
		}, need: PermGroupLots}},
		CmdLotsClear: append([]permVariant{
			{name: "manual", cmd: func(*harness) Command { return ClearLots{} }, need: PermDelete},
		}, paidVariants("", PermDelete, func(_ *harness, c PaidChoice) Command { return ClearLots{PaidBids: c} })...),
		CmdLotsReplace: append([]permVariant{
			{name: "append", cmd: func(*harness) Command {
				return ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonImport, Lots: []SavedLot{{Name: "S", Amount: 5}}}
			}, need: PermEditLots | PermChangeAmounts},
			{name: "replace manual", cmd: func(*harness) Command { return replaceLoad("") }, need: PermEditLots | PermChangeAmounts | PermDelete},
		}, paidVariants("replace", PermEditLots|PermChangeAmounts|PermDelete, func(_ *harness, c PaidChoice) Command { return replaceLoad(c) })...),
		CmdBidRemove: append([]permVariant{
			{name: "manual", cmd: func(h *harness) Command {
				a := h.lotByName("A")
				return RemoveBid{LotID: a.ID, BidID: a.Bids[0].ID}
			}, need: PermDelete},
		}, paidVariants("", PermDelete, func(h *harness, c PaidChoice) Command {
			return RemoveBid{LotID: id(h, "A"), BidID: "r1", PaidBids: c}
		})...),
		CmdQueueAdd:   {{cmd: func(*harness) Command { return AddPendingBid{Nickname: "v", Amount: 5} }, need: PermChangeAmounts}},
		CmdQueuePlace: {{cmd: func(h *harness) Command { return PlacePendingBid{BidID: queued(h), LotID: id(h, "A")} }, need: PermPlaceBids}},
		CmdQueueCreateLot: {{cmd: func(h *harness) Command {
			return CreateLotFromBid{BidID: queued(h), Name: "new"}
		}, need: PermPlaceBids}},
		CmdQueueSplit: {{cmd: func(h *harness) Command {
			return SplitBid{BidID: queued(h), Parts: []SplitPart{{LotID: id(h, "A"), Amount: 30}, {LotID: id(h, "B"), Amount: 10}}}
		}, need: PermSplit | PermViewAmounts}},
		CmdQueueDelete: append([]permVariant{
			{name: "manual", cmd: func(h *harness) Command { return DeletePendingBid{BidID: queued(h)} }, need: PermDelete},
		}, paidVariants("", PermDelete, func(_ *harness, c PaidChoice) Command { return DeletePendingBid{BidID: "r3", PaidBids: c} })...),
		CmdTimerStart:    {{cmd: func(*harness) Command { return StartTimer{} }, need: PermTimer}},
		CmdTimerPause:    {{cmd: func(h *harness) Command { h.do(streamer, StartTimer{}); return PauseTimer{} }, need: PermTimer}},
		CmdTimerReset:    {{cmd: func(h *harness) Command { h.do(streamer, AddTime{DeltaMs: 5000}); return ResetTimer{} }, need: PermTimer}},
		CmdTimerAdd:      {{cmd: func(*harness) Command { return AddTime{DeltaMs: 5000} }, need: PermTimer}},
		CmdTimerSet:      {{cmd: func(*harness) Command { return SetTime{RemainingMs: 5000} }, need: PermTimer}},
		CmdAuctionRename: {{cmd: func(*harness) Command { return RenameAuction{Name: "Other"} }, need: PermEditSettings}},
		CmdAuctionSetType: {{cmd: func(*harness) Command {
			return SetAuctionType{Type: "movies"}
		}, need: PermEditSettings}},
		CmdAuctionEnd: {{cmd: func(h *harness) Command { return EndAuction{WinnerLotID: ptr(id(h, "A"))} }, need: PermPickWinner}},
		CmdWheelSpin:  {{cmd: func(*harness) Command { return WheelSpin{} }, need: PermPickWinner}},
		CmdWheelConfirm: {{cmd: func(h *harness) Command {
			sp := h.do(streamer, WheelSpin{})
			h.now = h.now.Add(MaxSpinMs * time.Millisecond)
			return WheelConfirm{SpinSeq: sp[0].Seq}
		}, need: PermPickWinner}},
		CmdWheelStart: {{cmd: func(h *harness) Command {
			h.do(streamer, AddLot{Name: "second", Amount: 5})
			return WheelStart{Format: "dropout"}
		}, need: PermPickWinner}},
		CmdWheelCancel: {{cmd: func(h *harness) Command {
			h.do(streamer, AddLot{Name: "second", Amount: 5})
			h.do(streamer, WheelStart{Format: "dropout"})
			return WheelCancel{}
		}, need: PermPickWinner}},
		CmdWheelExclude: {{cmd: func(h *harness) Command { return WheelExclude{LotID: id(h, "A"), Out: true} }, need: PermPickWinner}},
		CmdWheelSeal:    {{cmd: func(*harness) Command { return WheelSeal{} }, need: PermPickWinner}},
		// Undo's own permission is 0; per target it is the producing command's plus Undo
		// others for someone else's event (m1 §2.6), here the streamer's lot.rename.
		CmdUndo: {{name: "others' rename", cmd: func(h *harness) Command {
			ev := h.do(streamer, RenameLot{LotID: id(h, "A"), Name: "z"})
			return Undo{Seqs: []int64{ev[0].Seq}}
		}, need: PermEditLots | PermUndoOthers}},
		CmdAIChoose: {{cmd: func(h *harness) Command {
			return ChooseCheckItem{BidID: checkedBid(h), ItemID: hades.ID}
		}, need: PermReviewAI}},
		CmdAIOverride: {{cmd: func(h *harness) Command {
			return OverrideCheck{BidID: checkedBid(h), Score: 8}
		}, need: PermReviewAI}},
		CmdAIRecheck: {{cmd: func(h *harness) Command { return RecheckBid{BidID: checkedBid(h)} }, need: PermReviewAI}},
		// The harness binds the history like the engine (PrepareRollback).
		CmdRollback: {{cmd: func(h *harness) Command {
			return Rollback{ToSeq: 1, SeenSeq: h.state.Seq}
		}, need: PermRollback | PermUndoOthers}},
	}
}

// TestPermissionsTable (m4-design §10.1): for every wire command and every single permission,
// a moderator holding every permission but that one is refused with forbidden exactly when
// §3.1 lists the permission for the command.
func TestPermissionsTable(t *testing.T) {
	table := permissionTable()
	if missing := slices.DeleteFunc(slices.Clone(ClientCommandTypes), func(typ string) bool { return table[typ] != nil }); len(missing) > 0 {
		t.Fatalf("wire commands without a row in the permissions table: %v", missing)
	}
	if extra := slices.DeleteFunc(slices.Sorted(maps.Keys(table)), func(typ string) bool {
		return slices.Contains(ClientCommandTypes, typ)
	}); len(extra) > 0 {
		t.Fatalf("rows for unknown wire commands: %v", extra)
	}
	run := func(t *testing.T, v permVariant, perms Permission) (Command, error) {
		t.Helper()
		var h *harness
		if v.paid {
			h = paidBoard(t)
		} else {
			h = permBoard(t)
		}
		cmd := v.cmd(h)
		_, err := h.try(Actor{Kind: ActorModerator, ID: "mod", Permissions: perms}, cmd)
		return cmd, err
	}
	for _, typ := range ClientCommandTypes {
		for _, v := range table[typ] {
			t.Run(typ+" "+v.name, func(t *testing.T) {
				cmd, err := run(t, v, AllPermissions)
				if got := commandName(cmd); got != typ {
					t.Fatalf("row %s sends %s", typ, got)
				}
				if CodeOf(err) != v.fails {
					t.Fatalf("with every permission: err = %v, want %q", err, v.fails)
				}
				for bit := Permission(1); bit < permEnd; bit <<= 1 {
					_, err := run(t, v, AllPermissions&^bit)
					if forbidden, want := CodeOf(err) == CodeForbidden, v.need.Has(bit); forbidden != want {
						t.Errorf("without %s: err = %v, want forbidden %v", bit, err, want)
					}
				}
			})
		}
	}
}

// TestPermissionVectors keeps testdata/permissions.json, which the frontend gates board
// controls with, in step with ClientCommandPermissions. Rewrite it with
//
//	go test ./internal/auction -run TestPermissionVectors -update
func TestPermissionVectors(t *testing.T) {
	const path = "testdata/permissions.json"
	data, err := json.MarshalIndent(ClientCommandPermissions(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	if *updateVectors {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	have, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (generate it with -update)", err)
	}
	if !bytes.Equal(have, data) {
		t.Errorf("%s is out of date; run go test ./internal/auction -run TestPermissionVectors -update", path)
	}
}

// TestClientCommandPermissionsMatchDecide proves the exported table describes what Decide
// enforces: for every sample command, the permissions the table derives are exactly the ones
// whose absence is refused, and holding just those is enough.
func TestClientCommandPermissionsMatchDecide(t *testing.T) {
	entries := map[string]CommandPermissions{}
	for _, e := range ClientCommandPermissions() {
		if _, dup := entries[e.Type]; dup {
			t.Fatalf("duplicate entry for %s", e.Type)
		}
		entries[e.Type] = e
	}
	for _, typ := range ClientCommandTypes {
		if _, ok := entries[typ]; !ok {
			t.Errorf("wire command %s has no entry in ClientCommandPermissions", typ)
		}
	}
	for typ := range entries {
		if !slices.Contains(ClientCommandTypes, typ) {
			t.Errorf("entry for unknown wire command %s", typ)
		}
	}
	parse := func(names []string) Permission {
		p, err := ParsePermissions(names)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	table := permissionTable()
	for _, typ := range ClientCommandTypes {
		e := entries[typ]
		for _, v := range table[typ] {
			t.Run(typ+" "+v.name, func(t *testing.T) {
				need := parse(e.Always)
				if typ == CmdLotAdd && v.name == "amount" {
					need |= parse(e.WithAmount)
				}
				if typ == CmdLotsReplace && v.name != "append" {
					need |= parse(e.UnlessAppend)
				}
				if v.paid {
					need |= parse(e.WithPaid)
				}
				if typ == CmdUndo { // per target (Notes): the sample's own need stands in
					need = v.need
				} else if need != v.need {
					t.Fatalf("table says %s, Decide enforces %s", need, v.need)
				}
				run := func(perms Permission) error {
					var h *harness
					if v.paid {
						h = paidBoard(t)
					} else {
						h = permBoard(t)
					}
					cmd := v.cmd(h)
					_, err := h.try(Actor{Kind: ActorModerator, ID: "mod", Permissions: perms}, cmd)
					return err
				}
				for bit := Permission(1); bit < permEnd; bit <<= 1 {
					if need.Has(bit) {
						if err := run(AllPermissions &^ bit); CodeOf(err) != CodeForbidden {
							t.Errorf("without %s: err = %v, want forbidden", bit, err)
						}
					}
				}
				if err := run(need); CodeOf(err) == CodeForbidden {
					t.Errorf("holding exactly %s: err = %v, want not forbidden", need, err)
				}
			})
		}
	}
}

func TestPresets(t *testing.T) {
	// m4-design §3.2; every preset sees amounts (PD-25).
	want := map[Preset][]PermissionName{
		PresetHelper: {PermissionNamePlaceBids, PermissionNameEditLots, PermissionNameGroupLots, PermissionNameViewAmounts},
		PresetModerator: {PermissionNamePlaceBids, PermissionNameEditLots, PermissionNameGroupLots, PermissionNameViewAmounts,
			PermissionNameSplit, PermissionNameDelete, PermissionNameReviewAI, PermissionNameTimer, PermissionNameUndoOthers},
		PresetCohost: {PermissionNamePlaceBids, PermissionNameEditLots, PermissionNameGroupLots,
			PermissionNameSplit, PermissionNameDelete, PermissionNameReviewAI, PermissionNameTimer, PermissionNameUndoOthers,
			PermissionNameChangeAmounts, PermissionNamePickWinner, PermissionNameRefunds, PermissionNameViewAmounts,
			PermissionNameRollback},
	}
	if len(Presets) != len(want) {
		t.Fatalf("Presets = %v", Presets)
	}
	for preset, names := range want {
		var p Permission
		for _, n := range names {
			bit, ok := permissionBit(string(n))
			if !ok {
				t.Fatalf("unknown name %s", n)
			}
			p |= bit
		}
		if Presets[preset] != p {
			t.Errorf("%s = %s, want %s", preset, Presets[preset], p)
		}
		if got := PresetOf(p); got != preset {
			t.Errorf("PresetOf(%s) = %s, want %s", p, got, preset)
		}
		if p.Has(PermEditSettings) {
			t.Errorf("%s has editSettings; it is off in every preset", preset)
		}
	}
	for _, p := range []Permission{0, AllPermissions, PermPlaceBids, Presets[PresetHelper] | PermTimer, Presets[PresetCohost] &^ PermRollback} {
		if got := PresetOf(p); got != PresetCustom {
			t.Errorf("PresetOf(%s) = %s, want custom", p, got)
		}
	}
	if ModeratorGrantable != AllPermissions {
		t.Error("every permission is grantable")
	}
}

func TestPermissionNames(t *testing.T) {
	// The bit order is stable (bits are appended, never reordered): grants and old clients
	// depend on it.
	order := []string{"placeBids", "editLots", "split", "delete", "changeAmounts", "reviewAI", "timer",
		"pickWinner", "refunds", "viewAmounts", "undoOthers", "groupLots", "editSettings", "rollback"}
	if got := AllPermissions.Names(); !slices.Equal(got, order) {
		t.Fatalf("Names = %v\nwant %v", got, order)
	}
	if bitsOf(AllPermissions) != len(order) || PermRollback != 1<<13 {
		t.Fatalf("%d bits, rollback = %b", bitsOf(AllPermissions), PermRollback)
	}
	if got := Permission(0).Names(); got == nil || len(got) != 0 {
		t.Errorf("Names(0) = %#v, want empty", got)
	}
	if s := (PermDelete | PermRollback).String(); s != "delete+rollback" {
		t.Errorf("String = %q", s)
	}
	// Round trip for every single bit, every preset and every set.
	for _, p := range []Permission{0, AllPermissions, Presets[PresetHelper], Presets[PresetModerator], Presets[PresetCohost],
		PermRollback | PermUndoOthers} {
		got, err := ParsePermissions(p.Names())
		if err != nil || got != p {
			t.Errorf("ParsePermissions(%v) = %s, %v; want %s", p.Names(), got, err, p)
		}
	}
	for bit := Permission(1); bit < permEnd; bit <<= 1 {
		if got, err := ParsePermissions(bit.Names()); err != nil || got != bit {
			t.Errorf("ParsePermissions(%v) = %s, %v", bit.Names(), got, err)
		}
	}
	// Any order, duplicates once, nil is none.
	if got, err := ParsePermissions([]string{"rollback", "placeBids", "rollback"}); err != nil || got != PermRollback|PermPlaceBids {
		t.Errorf("unordered: %s, %v", got, err)
	}
	if got, err := ParsePermissions(nil); err != nil || got != 0 {
		t.Errorf("nil: %s, %v", got, err)
	}
	for _, bad := range [][]string{{"manageModerators"}, {"placeBids", "PlaceBids"}, {""}, {"placeBids "}, {"none"}} {
		if got, err := ParsePermissions(bad); CodeOf(err) != CodeInvalid || got != 0 {
			t.Errorf("ParsePermissions(%q) = %s, %v; want invalid", bad, got, err)
		}
	}
}

func TestHistoryHooks(t *testing.T) {
	if n, ok := HistoryNeeded(Rollback{ToSeq: 7, SeenSeq: 9}); !ok || n != 7 {
		t.Errorf("HistoryNeeded(rollback 7) = %d, %v", n, ok)
	}
	for _, cmd := range []Command{Rollback{}, Rollback{ToSeq: -1}, Undo{Seqs: []int64{3}}, AddLot{Name: "x"}} {
		if n, ok := HistoryNeeded(cmd); ok || n != 0 {
			t.Errorf("HistoryNeeded(%#v) = %d, %v", cmd, n, ok)
		}
	}
	in := RollbackInput{ToSeq: 7, UpToSeq: 9}
	bound, ok := BindHistory(Rollback{ToSeq: 7, SeenSeq: 9}, in).(Rollback)
	if !ok || bound.in == nil || bound.in.ToSeq != 7 || bound.in.UpToSeq != 9 {
		t.Fatalf("BindHistory = %#v", bound)
	}
	if cmd := BindHistory(AddLot{Name: "x"}, in); cmd != (AddLot{Name: "x"}) {
		t.Errorf("BindHistory changed another command: %#v", cmd)
	}
}

func TestUndoable(t *testing.T) {
	h := permBoard(t)
	renamed := h.do(streamer, RenameLot{LotID: h.lotByName("A").ID, Name: "z"})[0]
	if !Undoable(renamed) {
		t.Error("a rename is undoable")
	}
	undo, err := h.undo(streamer, renamed.Seq)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range undo {
		if Undoable(e) {
			t.Errorf("%s of an undo (causation %d) is not undoable", e.Type, e.Causation)
		}
	}
	if Undoable(h.log[0]) {
		t.Error("AuctionCreated is not undoable")
	}
}
