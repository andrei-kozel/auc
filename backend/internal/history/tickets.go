package history

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"auc/backend/internal/auction"
	"auc/backend/internal/platform/db"
)

// ErrTicketNotFound: no ticket of verifiable random has this id.
var ErrTicketNotFound = errors.New("history: no such ticket")

// TicketRow is a ticket of verifiable random (m7-wheels-design §4). Seed, Draw and Cancelled
// are filled only when the result may be shown (Open).
type TicketRow struct {
	ID, AuctionID, Handle string
	N                     int
	Hash, Seed            string
	Draw                  *auction.TicketDraw
	Used                  bool // a spin or a game draws from it
	Open                  bool
	Cancelled             bool
	AuctionEnded          bool
	CreatedAt             time.Time
	Siblings              []TicketSibling // every ticket of the auction, by number
}

// TicketSibling is another ticket of the auction.
type TicketSibling struct {
	ID                    string
	N                     int
	Used, Open, Cancelled bool
}

// Ticket returns one ticket. The time decides what is open: a result appears here only once
// the wheel has stopped on screen.
func (q *PublicQueries) Ticket(ctx context.Context, id string, now time.Time) (TicketRow, error) {
	if u, err := uuid.Parse(id); err != nil || u.String() != id {
		return TicketRow{}, ErrTicketNotFound
	}
	var (
		t    TicketRow
		draw []byte
	)
	err := pgx.BeginTxFunc(ctx, q.Pool, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			SELECT t.id::text, t.auction_id::text, s.handle, t.n, t.hash, t.draw IS NOT NULL, a.status = 'ended', t.created_at,
			       COALESCE(t.open_at <= $2, false),
			       COALESCE(CASE WHEN t.open_at <= $2 THEN t.seed END, ''),
			       CASE WHEN t.open_at <= $2 THEN t.draw END,
			       COALESCE(t.open_at <= $2, false) AND t.cancelled
			  FROM wheel_tickets t JOIN auctions a ON a.id = t.auction_id JOIN streamers s ON s.user_id = t.streamer_id
			 WHERE t.id = $1`, id, now).
			Scan(&t.ID, &t.AuctionID, &t.Handle, &t.N, &t.Hash, &t.Used, &t.AuctionEnded, &t.CreatedAt,
				&t.Open, &t.Seed, &draw, &t.Cancelled); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT id::text, n, draw IS NOT NULL, COALESCE(open_at <= $2, false), COALESCE(open_at <= $2, false) AND cancelled
			  FROM wheel_tickets WHERE auction_id = $1 ORDER BY n LIMIT 1000`, t.AuctionID, now)
		if err != nil {
			return err
		}
		t.Siblings, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (TicketSibling, error) {
			var s TicketSibling
			return s, r.Scan(&s.ID, &s.N, &s.Used, &s.Open, &s.Cancelled)
		})
		return err
	})
	if db.IsNoRows(err) {
		return TicketRow{}, ErrTicketNotFound
	}
	if err != nil {
		return TicketRow{}, fmt.Errorf("history: ticket: %w", err)
	}
	if draw != nil {
		if err := json.Unmarshal(draw, &t.Draw); err != nil {
			return TicketRow{}, fmt.Errorf("history: ticket: %w", err)
		}
	}
	return t, nil
}
