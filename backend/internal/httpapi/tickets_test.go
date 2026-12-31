package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
)

func TestPublicTicket(t *testing.T) {
	f := newHistoryFixture(t)
	a := f.ended("Friday", time.Now().Add(-time.Hour), "Silksong", "fuck this", "Hidden lot")
	f.exec(`INSERT INTO public_redactions (id, streamer_id, kind, auction_id, lot_id) VALUES ($1, $2, 'lot', $3, $4)`,
		uuid.NewString(), f.streamer, a.ID, a.Lots[2].ID)
	seal := auction.Seal{Seed: strings.Repeat("ab", 32)}
	draw := auction.TicketDraw{Format: "dropout", Group: 2, Show: 10, Winner: a.Lots[0].ID, Out: []string{a.Lots[2].ID, a.Lots[1].ID}}
	for _, l := range a.Lots {
		draw.Slots = append(draw.Slots, auction.TicketSlot{Key: l.ID, Number: l.Number, Weight: 9_007_199_254_740_991})
	}
	raw, _ := json.Marshal(draw)
	ticket := func(n int, seed, draw any, openAt any, cancelled bool) string {
		id := uuid.NewString()
		f.exec(`INSERT INTO wheel_tickets (id, streamer_id, auction_id, n, hash, seed, draw, open_at, cancelled) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			id, f.streamer, a.ID, n, seal.Hash(), seed, draw, openAt, cancelled)
		return id
	}
	done := ticket(1, seal.Seed, raw, time.Now().Add(-time.Minute), false)
	turning := ticket(2, seal.Seed, raw, time.Now().Add(time.Hour), false)
	gaveUp := ticket(3, seal.Seed, raw, time.Now().Add(-time.Minute), true)
	unused := ticket(4, nil, nil, nil, false)
	get := func(id string) dto.WheelTicket {
		t.Helper()
		rec := f.get("/api/public/tickets/" + id)
		var v dto.WheelTicket
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		if h := rec.Header(); !strings.HasPrefix(h.Get("Cache-Control"), "public") || h.Get("Cache-Tag") == "" {
			t.Fatalf("headers %v", h)
		}
		return v
	}

	v := get(done)
	if v.State != "done" || v.Seed != seal.Seed || v.Hash != seal.Hash() || v.Draw.Winner != a.Lots[0].ID || len(v.Draw.Out) != 2 ||
		v.Draw.Slots[0] != (dto.TicketSlot{Key: a.Lots[0].ID, Number: 1, Name: "Silksong", Weight: "9007199254740991"}) || v.Handle != f.handle || v.Auction != a.ID {
		t.Fatalf("done: %+v %+v", v, v.Draw)
	}
	if n := v.Draw.Slots[1].Name; n == "" || strings.Contains(n, "fuck") {
		t.Errorf("the profanity filter did not run: %q", n)
	}
	if n := v.Draw.Slots[2].Name; n != "" {
		t.Errorf("a hidden lot name is shown: %q", n)
	}
	var states []string
	for _, r := range v.Tickets {
		states = append(states, r.State)
	}
	if strings.Join(states, " ") != "done playing cancelled unused" {
		t.Errorf("tickets %v", states)
	}

	// While the wheel turns nothing about the result is out.
	if rec := f.get("/api/public/tickets/" + turning); strings.Contains(rec.Body.String(), seal.Seed) || strings.Contains(rec.Body.String(), a.Lots[0].ID) {
		t.Fatalf("the result is out early: %s", rec.Body)
	}
	if v := get(turning); v.State != "playing" || v.Draw != nil {
		t.Fatalf("turning: %+v", v)
	}
	if v := get(gaveUp); v.State != "cancelled" || v.Seed == "" {
		t.Fatalf("given up: %+v", v)
	}
	if v := get(unused); v.State != "unused" || v.Seed != "" {
		t.Fatalf("unused: %+v", v)
	}

	// A hidden auction or a private page: the ticket stays, without names.
	f.exec(`UPDATE auctions SET public_hidden = true WHERE id = $1`, a.ID)
	if v := get(done); v.Draw.Slots[0].Name != "" || v.Handle != "" || v.Draw.Slots[0].Number != 1 {
		t.Fatalf("hidden auction: %+v", v.Draw.Slots[0])
	}

	wantError(t, f, "/api/public/tickets/"+uuid.NewString(), 404, dto.CodeNotFound)
	wantError(t, f, "/api/public/tickets/nope", 404, dto.CodeNotFound)
	wantError(t, f, "/api/public/tickets/"+strings.ToUpper(done), 404, dto.CodeNotFound)
	wantError(t, f, "/api/public/tickets/"+done+"?x=1", 400, dto.CodeBadRequest)
	f.exec(`UPDATE users SET blocked_at = now() WHERE id = $1`, f.streamer)
	wantError(t, f, "/api/public/tickets/"+done, 404, dto.CodeNotFound)
}
