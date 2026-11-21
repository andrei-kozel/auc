package httpapi

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"auc/backend/internal/engine"
)

// M1 review L18: a verify that finds no auction does not use up the user's quota, and the
// limit map is swept at most once per window.
func TestVerifyQuota(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	h := &auctionHandlers{logger: logger, engine: engine.New(nil, logger, nil, engine.Options{}), verifyLast: map[string]time.Time{}}
	verify := func(uid, id string) int {
		r := httptest.NewRequest("GET", "/api/v1/auctions/"+id+"/verify", nil)
		r.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		h.verify(rec, r, uid)
		return rec.Code
	}
	for i := range 3 {
		if code := verify("u1", "not-an-auction"); code != http.StatusNotFound {
			t.Fatalf("verify %d of a missing auction: %d, want 404 every time", i, code)
		}
	}
	if len(h.verifyLast) != 0 {
		t.Fatalf("quota kept after 404s: %v", h.verifyLast)
	}
	// A stale entry of another user is dropped by the next sweep, not before.
	h.verifyLast["old"] = time.Now().Add(-time.Minute)
	h.verifySwept = time.Now()
	verify("u2", "not-an-auction")
	if _, ok := h.verifyLast["old"]; !ok {
		t.Fatal("swept again within the window")
	}
	h.verifySwept = time.Now().Add(-time.Minute)
	verify("u2", "not-an-auction")
	if _, ok := h.verifyLast["old"]; ok {
		t.Fatal("stale entry not swept")
	}
}
