package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// writeTickets stores what a batch did to the tickets of verifiable random (m7-wheels-design
// §4). A seed is written only once its result is drawn; readers show it from open_at on
// (httpapi/tickets.go).
func writeTickets(ctx context.Context, tx pgx.Tx, b commitBatch) error {
	for _, t := range b.Tickets {
		if t.New {
			if _, err := tx.Exec(ctx, `INSERT INTO wheel_tickets (id, streamer_id, auction_id, n, hash) VALUES ($1, $2, $3, $4, $5)`,
				t.Seal.ID, b.StreamerID, b.AuctionID, t.Seal.N, t.Seal.Hash()); err != nil {
				return fmt.Errorf("insert wheel ticket: %w", err)
			}
			continue
		}
		var (
			draw   []byte
			seed   *string
			openAt *time.Time
		)
		if t.Draw != nil {
			raw, err := json.Marshal(t.Draw)
			if err != nil {
				return err
			}
			draw = raw
		}
		if !t.OpenAt.IsZero() {
			seed, openAt = &t.Seal.Seed, &t.OpenAt
		}
		tag, err := tx.Exec(ctx, `UPDATE wheel_tickets SET draw = COALESCE($3, draw), seed = $4, open_at = $5, cancelled = $6
			WHERE id = $1 AND auction_id = $2`, t.Seal.ID, b.AuctionID, draw, seed, openAt, t.Cancelled)
		if err != nil {
			return fmt.Errorf("update wheel ticket: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("wheel ticket %s does not exist", t.Seal.ID)
		}
	}
	return nil
}
