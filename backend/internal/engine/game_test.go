package engine

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
)

// wantNoSecrets: nothing sent to clients holds a seed before its result, and a game DTO has no
// place for the winner a dropout drew first (m7-wheels-design §3).
func wantNoSecrets(t *testing.T, s *auction.Auction, evs []dto.LiveEvent, st dto.AuctionState) {
	t.Helper()
	raw, err := json.Marshal([]any{evs, st})
	if err != nil {
		t.Fatal(err)
	}
	if s.Seal != nil && strings.Contains(string(raw), s.Seal.Seed) {
		t.Fatal("the next seed was sent")
	}
	if g := s.Game; g != nil && !g.Over() && g.Seal != nil && strings.Contains(string(raw), g.Seal.Seed) {
		t.Fatal("the seed of a running game was sent")
	}
	if g := st.Game; g != nil && len(g.Left) > 1 {
		one, _ := json.Marshal(g)
		var keys map[string]json.RawMessage
		_ = json.Unmarshal(one, &keys)
		for k := range keys {
			if strings.Contains(strings.ToLower(k), "winner") {
				t.Fatalf("the game DTO has %q", k)
			}
		}
	}
}

// A verifiable dropout on a real database: tickets follow the game, the log and the state hold
// no secret, a restart continues it and the auction ends with method dropout.
func TestWheelGameEndToEnd(t *testing.T) {
	h := newHarness(t)
	clock := &testClock{}
	set := func(o *Options) { o.Now = clock.now; o.Random = seededRandom(3); o.SpinBurst = 100 }
	e := h.engine("inst-1", set)
	ctx := context.Background()
	if _, err := h.pool.Exec(ctx, `INSERT INTO streamer_settings (streamer_id, version, settings) VALUES ($1, 1, '{"wheel":{"verifiable":true}}')`, h.user); err != nil {
		t.Fatal(err)
	}
	id := h.wheelAuction(e)
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "Extra", Amount: 70}))
	submit := func(typ string, cmd any) error {
		_, err := e.Submit(ctx, h.user, id, cmdReq(typ, cmd))
		return err
	}
	wantCode(t, "start without a seal", submit(auction.CmdWheelStart, auction.WheelStart{Format: "dropout"}), 409, dto.CodeSealRequired)
	h.submit(e, id, cmdReq(auction.CmdWheelSeal, auction.WheelSeal{}))
	seal := h.state(e, id).Seal
	if seal == nil || seal.N != 1 || len(seal.Hash) != 64 || seal.Seed != "" {
		t.Fatalf("seal %+v", seal)
	}
	h.submit(e, id, cmdReq(auction.CmdWheelStart, auction.WheelStart{Format: "dropout"}))
	wantCode(t, "second start", submit(auction.CmdWheelStart, auction.WheelStart{Format: "battle"}), 409, dto.CodeGameRunning)

	type ticket struct {
		seed           *string
		draw           []byte
		open, canceled bool
	}
	read := func(n int) (tk ticket) {
		t.Helper()
		if err := h.pool.QueryRow(ctx, `SELECT seed, draw, open_at IS NOT NULL, cancelled FROM wheel_tickets WHERE auction_id = $1 AND n = $2`, id, n).
			Scan(&tk.seed, &tk.draw, &tk.open, &tk.canceled); err != nil {
			t.Fatal(err)
		}
		return tk
	}
	if tk := read(1); tk.seed != nil || tk.open || !strings.Contains(string(tk.draw), `"dropout"`) || strings.Contains(string(tk.draw), "winner") {
		t.Fatalf("ticket of a running game: %+v %s", tk, tk.draw)
	}

	h.submit(e, id, cmdReq(auction.CmdWheelSpin, auction.WheelSpin{}))
	before := h.state(e, id)
	if before.Game.Round != 1 || before.Spin.Seal != nil || before.Game.Seal.Seed != "" {
		t.Fatalf("round 1: %+v", before.Game)
	}
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := e.Drain(dctx); err != nil {
		t.Fatal(err)
	}
	e = h.engine("inst-2", set) // a restart goes on with the same game
	if g := h.state(e, id).Game; g == nil || g.Round != 1 || !slices.Equal(g.Out, before.Game.Out) || !g.Current {
		t.Fatalf("after the restart: %+v", g)
	}
	for len(h.state(e, id).Game.Left) > 1 {
		clock.past(h.state(e, id).Spin)
		h.submit(e, id, cmdReq(auction.CmdWheelSpin, auction.WheelSpin{}))
	}
	st := h.state(e, id)
	if tk := read(1); tk.seed == nil || *tk.seed != st.Spin.Seal.Seed || !strings.Contains(string(tk.draw), st.Game.Left[0].Key) || tk.canceled {
		t.Fatalf("ticket after the game: %+v %s", tk, tk.draw)
	}
	if tk := read(2); tk.seed != nil || tk.draw != nil {
		t.Fatalf("the next ticket: %+v", tk)
	}
	h.submit(e, id, cmdReq(auction.CmdWheelConfirm, auction.WheelConfirm{SpinSeq: st.Spin.Seq}))
	if w := h.state(e, id).Auction.Winner; w.Method != "dropout" || w.LotID != st.Game.Left[0].Key {
		t.Fatalf("winner %+v", w)
	}
	var method string
	if err := h.pool.QueryRow(ctx, `SELECT end_method FROM auctions WHERE id = $1`, id).Scan(&method); err != nil || method != "dropout" {
		t.Fatalf("end_method %q, %v", method, err)
	}
}
