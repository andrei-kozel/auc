package dto

import (
	"encoding/json"
	"reflect"
	"testing"
)

// amountKeys are the JSON keys a masked frame must never carry, at any depth.
var amountKeys = map[string]bool{"amount": true, "originalAmount": true, "currency": true}

// findAmountKeys returns the paths of every amount key in the JSON document v.
func findAmountKeys(v any, path string, out *[]string) {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			if amountKeys[k] {
				*out = append(*out, path+"."+k)
			}
			findAmountKeys(child, path+"."+k, out)
		}
	case []any:
		for _, child := range x {
			findAmountKeys(child, path+"[]", out)
		}
	}
}

// AssertNoAmounts fails t when the JSON in data carries a bid amount anywhere.
func assertNoAmounts(t *testing.T, what string, data []byte) {
	t.Helper()
	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var found []string
	findAmountKeys(doc, "$", &found)
	if len(found) > 0 {
		t.Errorf("%s carries amounts at %v: %s", what, found, data)
	}
}

func fullView() PrivilegedView { return PrivilegedView{ViewAmounts: true, Names: names} }

func sampleState() AuctionState {
	lot := NewLot(sampleLot(), 1500, fullView())
	return AuctionState{
		Seq: 7, Lots: []Lot{lot},
		Pending: []Bid{NewBid(sampleLot().Bids[0], fullView())},
	}
}

func TestMaskStateStripsEveryAmountAndKeepsTotals(t *testing.T) {
	full := sampleState()
	masked := MaskState(full)
	assertNoAmounts(t, "masked state", []byte(marshal(t, masked)))
	if masked.Lots[0].Total != 1500 || masked.Lots[0].Effective != 1500 {
		t.Errorf("masked lot lost its totals: %+v", masked.Lots[0].LotHeader)
	}
	if masked.Lots[0].Bids[0].Nickname != "viewer_one" || masked.Pending[0].ID != "bid-secret-1" {
		t.Errorf("masked state lost non-amount fields: %+v", masked)
	}
	// The input is shared with the full audience: it must keep its amounts.
	if full.Lots[0].Bids[0].Amount == nil || full.Pending[0].Amount == nil || full.Lots[0].Bids[0].Currency != "EUR" {
		t.Errorf("MaskState mutated its input: %+v", full)
	}
}

func TestMaskAmountsCoversEveryBidCarryingOp(t *testing.T) {
	st := sampleState()
	lot := st.Lots[0]
	bid := st.Pending[0]
	idx := 0
	full := LiveEvent{Seq: 8, Type: "Mixed", Ops: []Op{
		{Op: OpBidAdd, Where: WherePending, Index: &idx, Bid: &bid},
		{Op: OpLotAdd, Index: &idx, Lot: &lot},
		{Op: OpReset, State: &st},
		{Op: OpLotUpdate, Header: &lot.LotHeader},
		{Op: OpBidRemove, BidID: "bid-secret-1"},
	}}
	before := marshal(t, full)
	masked := MaskAmounts(full)
	assertNoAmounts(t, "masked event", []byte(marshal(t, masked)))
	if after := marshal(t, full); after != before {
		t.Errorf("MaskAmounts mutated its input:\n before %s\n after  %s", before, after)
	}
	if masked.Ops[3].Header.Total != 1500 {
		t.Errorf("lot.update lost the total: %+v", masked.Ops[3].Header)
	}
}

// TestOnlyMaskedOpsCarryBids guards MaskAmounts: an op field that can hold a bid, other than
// Bid, Lot and State, would go out unmasked. A new one fails here until MaskAmounts covers it.
func TestOnlyMaskedOpsCarryBids(t *testing.T) {
	covered := map[string]bool{"Bid": true, "Lot": true, "State": true}
	bidT := reflect.TypeFor[Bid]()
	var holds func(t reflect.Type, seen map[reflect.Type]bool) bool
	holds = func(t reflect.Type, seen map[reflect.Type]bool) bool {
		if t == bidT {
			return true
		}
		if seen[t] {
			return false
		}
		seen[t] = true
		switch t.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
			return holds(t.Elem(), seen)
		case reflect.Struct:
			for i := range t.NumField() {
				if holds(t.Field(i).Type, seen) {
					return true
				}
			}
		case reflect.Interface:
			return true
		}
		return false
	}
	opT := reflect.TypeFor[Op]()
	for i := range opT.NumField() {
		f := opT.Field(i)
		if holds(f.Type, map[reflect.Type]bool{}) && !covered[f.Name] {
			t.Errorf("Op.%s can carry a bid but MaskAmounts does not mask it", f.Name)
		}
	}
}
