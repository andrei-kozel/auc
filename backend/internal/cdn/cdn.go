// Package cdn queues and sends Cloudflare cache purges by tag (docs/architecture/m5-design.md
// §4.3). Rule V3: every write that can change a public response inserts its purge tag into
// cdn_purges in the same transaction as the write (Queue, QueueStreamer); the periodic job
// cdn.purge sends the queued tags, at most 100 per request, every 15 s. Nothing else in the
// code calls Cloudflare.
package cdn

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"

	"auc/backend/internal/platform/httpx"
)

// Tags (Cache-Tag values; see httpx.PublicCache).
const (
	TagHTML = httpx.TagHTML // SPA HTML and the public client config: purged by every deploy
	TagLive = httpx.TagLive // every live-board response
)

// maxTagLen is cdn_purges.tag's limit (and Cloudflare's per tag is larger).
const maxTagLen = 64

// StreamerTag is the purge tag of everything public about one streamer.
func StreamerTag(handle string) string { return httpx.StreamerTag(handle) }

// Execer is a transaction or a pool: Queue runs in the caller's transaction.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Queue inserts tags into cdn_purges; a tag already queued keeps its place (coalescing).
// Call it inside the transaction of the write the tags describe (V3).
func Queue(ctx context.Context, q Execer, tags ...string) error {
	if len(tags) == 0 {
		return nil
	}
	for _, t := range tags {
		if t == "" || len(t) > maxTagLen {
			return fmt.Errorf("cdn: bad purge tag %q", t)
		}
	}
	if _, err := q.Exec(ctx, `
		INSERT INTO cdn_purges (tag) SELECT DISTINCT unnest($1::text[])
		ON CONFLICT (tag) DO UPDATE SET queued_at = now(), claim_id = NULL, claimed_at = NULL`, tags); err != nil {
		return fmt.Errorf("cdn: queue purge: %w", err)
	}
	return nil
}

// QueueStreamer queues the tag of each streamer's page by user id (a write that knows the
// streamer but not the handle). Ids without a streamers row are skipped.
func QueueStreamer(ctx context.Context, q Execer, streamerIDs ...string) error {
	if len(streamerIDs) == 0 {
		return nil
	}
	if _, err := q.Exec(ctx, `
		INSERT INTO cdn_purges (tag)
		SELECT DISTINCT 's:' || handle FROM streamers WHERE user_id = ANY($1::uuid[])
		ON CONFLICT (tag) DO UPDATE SET queued_at = now(), claim_id = NULL, claimed_at = NULL`, streamerIDs); err != nil {
		return fmt.Errorf("cdn: queue streamer purge: %w", err)
	}
	return nil
}
