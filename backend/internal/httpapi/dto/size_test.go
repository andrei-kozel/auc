package dto

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/history"
)

// gzipSize is the gzip size of v's JSON (Cloudflare compresses public JSON).
func gzipSize(t *testing.T, v any) (raw, gz int) {
	t.Helper()
	body, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	w, _ := gzip.NewWriterLevel(&b, gzip.DefaultCompression)
	_, _ = w.Write(body)
	_ = w.Close()
	return len(body), b.Len()
}

// detailBudget is m5-design §10.1: an auction detail with 50 lots is ≤ 16 KB gzip (PD5-23).
const detailBudget = 16 << 10

// TestPublicResponseSizes (M5-11, m5-design §10.1) renders the public history DTOs for a
// 50-lot fixture with every switch on (totals, contributors: the largest form) and logs their
// sizes; the detail must stay within 16 KB gzip.
func TestPublicResponseSizes(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 11))
	word := func(n int) string {
		const letters = "abcdefghijklmnopqrstuvwxyz0123456789_"
		b := make([]byte, n)
		for i := range b {
			b[i] = letters[rng.IntN(len(letters))]
		}
		return string(b)
	}
	ended := time.Date(2026, 11, 20, 21, 0, 0, 0, time.UTC)
	eff, pool := int64(9000), int64(150_000)
	a := history.AuctionRow{ID: "0193b5a0-7c1e-7b7e-9f0e-2a1b3c4d5e6f", Name: "Friday games: viewers choose " + word(8),
		Type: "games", CreatedAt: ended.Add(-2 * time.Hour), EndedAt: ended, EndMethod: "wheel", LotCount: 50,
		ParticipantCount: 180, WinnerNumber: 7, WinnerName: "Hollow Knight: Silksong", WinnerEffective: &eff, WinnerPool: &pool}
	lots := make([]history.LotRowPublic, 50)
	for i := range lots {
		l := history.LotRowPublic{ID: fmt.Sprintf("0193b5a0-7c1e-7b7e-9f0e-%012d", i), Number: i + 1,
			Name: "Game " + word(6+rng.IntN(20)), Type: "games", Total: int64(10_000 - i*150), Effective: int64(10_000 - i*150),
			Place: i + 1, Won: i == 0, BidderCount: 20 + rng.IntN(30)}
		if i%2 == 0 {
			l.Links = []auction.Link{{Kind: "steam", URL: fmt.Sprintf("https://store.steampowered.com/app/%d/%s/", 100000+rng.IntN(900000), word(12))}}
		}
		for range 20 { // the most contributors a lot shows
			l.Contributors = append(l.Contributors, word(4+rng.IntN(12)))
		}
		lots[i] = l
	}
	all := PublicSettings{ShowNicknames: true, ShowHistoryTotals: true}

	detail := NewPublicAuctionDetail(a, lots, all, nil)
	raw, gz := gzipSize(t, detail)
	t.Logf("detail, 50 lots, every switch on: %d bytes, %d gzip", raw, gz)
	if gz > detailBudget {
		t.Errorf("detail is %d bytes gzip, budget %d", gz, detailBudget)
	}
	raw, gz = gzipSize(t, NewPublicAuctionDetail(a, lots, DefaultPublicSettings(), nil))
	t.Logf("detail, 50 lots, defaults: %d bytes, %d gzip", raw, gz)

	rows := make([]history.AuctionRow, 20)
	for i := range rows {
		rows[i] = a
		rows[i].Name = "Auction " + word(20)
	}
	raw, gz = gzipSize(t, NewPublicAuctionList(rows, "eyJ0IjoiMjAyNi0xMS0yMFQyMTowMDowMFoiLCJpIjoiMDE5M2I1YTAifQ", all, nil))
	t.Logf("auction list, 20 items: %d bytes, %d gzip", raw, gz)

	ranks := make([]history.ParticipantRank, 50)
	for i := range ranks {
		ranks[i] = history.ParticipantRank{Nickname: word(4 + rng.IntN(12)), Bids: 500 - i, Auctions: 40, Wins: 2}
	}
	raw, gz = gzipSize(t, NewPublicParticipantList(ranks, all, nil))
	t.Logf("participants, 50: %d bytes, %d gzip", raw, gz)

	popular := make([]history.PopularLot, 50)
	for i := range popular {
		popular[i] = history.PopularLot{Name: "Game " + word(15), Links: lots[i%50].Links, Auctions: 10, Bidders: 80, Wins: 1}
	}
	raw, gz = gzipSize(t, NewPublicPopularLots("games", popular, nil))
	t.Logf("popular lots, 50: %d bytes, %d gzip", raw, gz)
}
