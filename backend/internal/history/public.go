package history

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
	"auc/backend/internal/platform/db"
)

// Public read queries (m5-design §3.4). Every query filters to ended, projected auctions the
// streamer did not hide; nicknames come from participants at read time without erased,
// redacted or staff participants. Callers apply the streamer's switches and the profanity
// filter (the dto builders, V1).

// PublicPageSize is the auction list's page size; PublicTop the rankings' length.
const (
	PublicPageSize   = 20
	PublicTop        = 50
	ContributorLimit = 20
	// publicWindow bounds the rankings and popular lots to the last 366 days.
	publicWindow = "366 days"
)

// ErrBadCursor: the cursor is not one this server made.
var ErrBadCursor = errors.New("history: bad cursor")

// ErrAuctionNotFound: unknown, live, hidden, not projected yet, or another streamer's.
var ErrAuctionNotFound = errors.New("history: no such public auction")

// PublicQueries runs the public read queries.
type PublicQueries struct {
	Pool *pgxpool.Pool
}

// AuctionRow is an ended auction for the public list and detail.
type AuctionRow struct {
	ID, Name, Type, TypeLabel string
	CreatedAt, EndedAt        time.Time
	EndMethod                 string // topBid | wheel | none
	LotCount                  int
	ParticipantCount          int
	// The winning lot (EndMethod topBid or wheel), from history_lots.
	WinnerNumber     int
	WinnerName       string
	WinnerNameHidden bool
	WinnerEffective  *int64
	WinnerPool       *int64
}

// HasWinner reports whether the auction ended with a winning lot.
func (a AuctionRow) HasWinner() bool {
	return (a.EndMethod == string(auction.EndTopBid) || a.EndMethod == string(auction.EndWheel)) && a.WinnerNumber > 0
}

// AuctionFilter narrows the public list. Zero values do not filter. ParticipantIDs non-nil
// (possibly empty: nobody matches) limits to auctions those participants bid in.
type AuctionFilter struct {
	Type           string
	From, To       time.Time // ended_at ∈ [From, To)
	ParticipantIDs []string
	Cursor         string
}

// cursor is the keyset position (ended_at, id) of the last row of a page.
type cursor struct {
	At time.Time `json:"t"`
	ID string    `json:"i"`
}

// EncodeCursor makes the opaque cursor after a row.
func EncodeCursor(endedAt time.Time, id string) string {
	raw, _ := json.Marshal(cursor{At: endedAt.UTC(), ID: id})
	return base64.RawURLEncoding.EncodeToString(raw)
}

// DecodeCursor parses a cursor made by EncodeCursor.
func DecodeCursor(s string) (time.Time, string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return time.Time{}, "", ErrBadCursor
	}
	var c cursor
	if err := json.Unmarshal(raw, &c); err != nil || c.At.IsZero() {
		return time.Time{}, "", ErrBadCursor
	}
	if _, err := uuid.Parse(c.ID); err != nil {
		return time.Time{}, "", ErrBadCursor
	}
	return c.At, c.ID, nil
}

const auctionColumns = `a.id::text, a.name, a.type, a.type_label, a.created_at, a.ended_at, a.end_method,
	COALESCE(a.lot_count, 0), COALESCE(a.participant_count, 0),
	COALESCE(wl.number, 0), COALESCE(wl.name, ''),
	EXISTS (SELECT 1 FROM public_redactions r WHERE r.kind = 'lot' AND r.auction_id = a.id AND r.lot_id = a.winner_lot_id),
	a.winner_effective, a.winner_pool`

const auctionFrom = `auctions a
	LEFT JOIN history_lots wl ON wl.auction_id = a.id AND wl.lot_id = a.winner_lot_id`

func scanAuction(row pgx.CollectableRow) (AuctionRow, error) {
	var a AuctionRow
	err := row.Scan(&a.ID, &a.Name, &a.Type, &a.TypeLabel, &a.CreatedAt, &a.EndedAt, &a.EndMethod,
		&a.LotCount, &a.ParticipantCount, &a.WinnerNumber, &a.WinnerName, &a.WinnerNameHidden,
		&a.WinnerEffective, &a.WinnerPool)
	return a, err
}

// auctionsSQL is the list query for a filter (the cursor must decode).
func auctionsSQL(streamerID string, f AuctionFilter) (string, []any) {
	where := []string{`a.streamer_id = $1`, `a.status = 'ended'`, `NOT a.public_hidden`, `a.history_version IS NOT NULL`}
	args := []any{streamerID}
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if f.Type != "" {
		where = append(where, `a.type = `+arg(f.Type))
	}
	if !f.From.IsZero() {
		where = append(where, `a.ended_at >= `+arg(f.From))
	}
	if !f.To.IsZero() {
		where = append(where, `a.ended_at < `+arg(f.To))
	}
	if f.ParticipantIDs != nil {
		where = append(where, `EXISTS (SELECT 1 FROM history_participants hp WHERE hp.auction_id = a.id AND hp.participant_id = ANY(`+
			arg(f.ParticipantIDs)+`::uuid[]))`)
	}
	if f.Cursor != "" {
		at, id, _ := DecodeCursor(f.Cursor)
		where = append(where, `(a.ended_at, a.id) < (`+arg(at)+`, `+arg(id)+`::uuid)`)
	}
	// security: every value is a bind parameter; the SQL text is built from constants only.
	return `SELECT ` + auctionColumns + ` FROM ` + auctionFrom + ` WHERE ` + strings.Join(where, ` AND `) +
		fmt.Sprintf(` ORDER BY a.ended_at DESC, a.id DESC LIMIT %d`, PublicPageSize+1), args
}

// Auctions returns one page of the streamer's public auctions, newest first, and the cursor
// of the next page ("" on the last).
func (q *PublicQueries) Auctions(ctx context.Context, streamerID string, f AuctionFilter) ([]AuctionRow, string, error) {
	if f.ParticipantIDs != nil && len(f.ParticipantIDs) == 0 {
		return []AuctionRow{}, "", nil
	}
	if f.Cursor != "" {
		if _, _, err := DecodeCursor(f.Cursor); err != nil {
			return nil, "", err
		}
	}
	sql, args := auctionsSQL(streamerID, f)
	rows, err := q.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, "", fmt.Errorf("history: public auctions: %w", err)
	}
	out, err := pgx.CollectRows(rows, scanAuction)
	if err != nil {
		return nil, "", fmt.Errorf("history: public auctions: %w", err)
	}
	next := ""
	if len(out) > PublicPageSize {
		out = out[:PublicPageSize]
		last := out[len(out)-1]
		next = EncodeCursor(last.EndedAt, last.ID)
	}
	return out, next, nil
}

// ParticipantsByNickname resolves an exact, case-insensitive nickname to the streamer's
// public participant ids (not erased, not staff, not hidden). Never nil.
func (q *PublicQueries) ParticipantsByNickname(ctx context.Context, streamerID, nickname string) ([]string, error) {
	rows, err := q.Pool.Query(ctx, nicknameSQL, streamerID, nickname)
	if err != nil {
		return nil, fmt.Errorf("history: nickname lookup: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("history: nickname lookup: %w", err)
	}
	if ids == nil {
		ids = []string{}
	}
	return ids, nil
}

// LotRowPublic is a lot of an ended auction on the public detail page.
type LotRowPublic struct {
	ID          string
	Number      int
	Name        string
	NameHidden  bool
	Type        string
	Links       []auction.Link
	Exclusive   string // auction.Lot.Exclusive
	Total       int64
	Effective   int64
	Place       int
	Won         bool
	BidderCount int
	// Contributors are the first ContributorLimit public nicknames by first bid (filled only
	// when asked for).
	Contributors []string
}

// Auction returns one public auction and its lots by place. withContributors adds the
// public nicknames per lot. ErrAuctionNotFound for anything not public.
func (q *PublicQueries) Auction(ctx context.Context, streamerID, auctionID string, withContributors bool) (AuctionRow, []LotRowPublic, error) {
	if _, err := uuid.Parse(auctionID); err != nil {
		return AuctionRow{}, nil, ErrAuctionNotFound
	}
	var (
		a    AuctionRow
		lots []LotRowPublic
	)
	err := pgx.BeginTxFunc(ctx, q.Pool, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, detailSQL, auctionID, streamerID)
		if err != nil {
			return err
		}
		a, err = pgx.CollectExactlyOneRow(rows, scanAuction)
		if db.IsNoRows(err) {
			return ErrAuctionNotFound
		}
		if err != nil {
			return err
		}
		rows, err = tx.Query(ctx, detailLotsSQL, auctionID)
		if err != nil {
			return err
		}
		lots, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (LotRowPublic, error) {
			var l LotRowPublic
			var links []byte
			if err := row.Scan(&l.ID, &l.Number, &l.Name, &l.NameHidden, &l.Type, &links, &l.Exclusive, &l.Total, &l.Effective,
				&l.Place, &l.Won, &l.BidderCount); err != nil {
				return l, err
			}
			return l, json.Unmarshal(links, &l.Links)
		})
		if err != nil || !withContributors || len(lots) == 0 {
			return err
		}
		byLot := make(map[string]int, len(lots))
		for i, l := range lots {
			byLot[l.ID] = i
		}
		rows, err = tx.Query(ctx, contributorsSQL, auctionID, streamerID, ContributorLimit)
		if err != nil {
			return err
		}
		var lotID, nick string
		_, err = pgx.ForEachRow(rows, []any{&lotID, &nick}, func() error {
			if i, ok := byLot[lotID]; ok {
				lots[i].Contributors = append(lots[i].Contributors, nick)
			}
			return nil
		})
		return err
	})
	if errors.Is(err, ErrAuctionNotFound) {
		return AuctionRow{}, nil, err
	}
	if err != nil {
		return AuctionRow{}, nil, fmt.Errorf("history: public auction: %w", err)
	}
	return a, lots, nil
}

// ParticipantRank is one row of the most active participants.
type ParticipantRank struct {
	Nickname string
	Bids     int
	Auctions int
	Wins     int
}

// Participants ranks the streamer's public participants of the last 366 days by bids,
// then auctions, then nickname (top PublicTop). typ "" = every auction type.
func (q *PublicQueries) Participants(ctx context.Context, streamerID, typ string) ([]ParticipantRank, error) {
	rows, err := q.Pool.Query(ctx, participantsSQL, streamerID, typ, PublicTop)
	if err != nil {
		return nil, fmt.Errorf("history: public participants: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ParticipantRank, error) {
		var p ParticipantRank
		return p, row.Scan(&p.Nickname, &p.Bids, &p.Auctions, &p.Wins)
	})
	if err != nil {
		return nil, fmt.Errorf("history: public participants: %w", err)
	}
	return out, nil
}

// PopularLot is one "same lot" group.
type PopularLot struct {
	Key       string
	Name      string
	Links     []auction.Link
	Exclusive string
	Auctions  int
	Bidders   int
	Wins      int
}

// PopularLots groups the streamer's public lots of one lot type over the last 366 days by
// lot key: auctions entered, distinct non-staff bidders, wins; name and links of the latest
// lot whose name is not hidden (by ended_at, auction id, number, As built M5 PR 2). A group
// whose every name an admin hid is left out.
func (q *PublicQueries) PopularLots(ctx context.Context, streamerID, lotType string) ([]PopularLot, error) {
	var out []PopularLot
	err := pgx.BeginTxFunc(ctx, q.Pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		// The distinct (lot key, bidder) pairs of a busy year are ~300,000 rows: sorted in
		// memory instead of on disk (As built M5 PR 7). Once per hour per URL at the edge.
		if _, err := tx.Exec(ctx, `SET LOCAL work_mem = '`+popularLotsWorkMem+`'`); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, popularLotsSQL, streamerID, lotType, PublicTop)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, scanPopularLot)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("history: popular lots: %w", err)
	}
	return out, nil
}

// popularLotsWorkMem is PopularLots' work_mem.
const popularLotsWorkMem = "32MB"

func scanPopularLot(row pgx.CollectableRow) (PopularLot, error) {
	var (
		p     PopularLot
		links []byte
	)
	if err := row.Scan(&p.Key, &p.Name, &links, &p.Exclusive, &p.Auctions, &p.Wins, &p.Bidders); err != nil {
		return p, err
	}
	return p, json.Unmarshal(links, &p.Links)
}

// The public queries, also run by the EXPLAIN test (§3.4).
const (
	nicknameSQL = `
		SELECT p.id::text FROM participants p
		 WHERE p.streamer_id = $1 AND lower(p.nickname) = lower($2)
		   AND p.erased_at IS NULL AND p.source_user_key NOT LIKE 'user:%'
		   AND NOT EXISTS (SELECT 1 FROM public_redactions r WHERE r.streamer_id = $1 AND r.participant_id = p.id)`
	detailSQL = `SELECT ` + auctionColumns + ` FROM ` + auctionFrom + `
			 WHERE a.id = $1 AND a.streamer_id = $2 AND a.status = 'ended' AND NOT a.public_hidden AND a.history_version IS NOT NULL`
	detailLotsSQL = `
			SELECT hl.lot_id::text, hl.number, hl.name,
			       EXISTS (SELECT 1 FROM public_redactions r WHERE r.kind = 'lot' AND r.auction_id = hl.auction_id AND r.lot_id = hl.lot_id),
			       hl.type, hl.links, hl.exclusive, hl.total, hl.effective, hl.place, hl.won, hl.bidder_count
			  FROM history_lots hl WHERE hl.auction_id = $1 ORDER BY hl.place`
	contributorsSQL = `
			WITH first_bid AS (
			  SELECT hb.lot_id, hb.participant_id, min(hb.created_at) AS first_at
			    FROM history_bids hb
			   WHERE hb.auction_id = $1 AND NOT hb.staff
			   GROUP BY hb.lot_id, hb.participant_id)
			SELECT lot_id::text, nickname FROM (
			  SELECT f.lot_id, p.nickname, row_number() OVER (PARTITION BY f.lot_id ORDER BY f.first_at, p.id) AS n
			    FROM first_bid f JOIN participants p ON p.id = f.participant_id AND p.erased_at IS NULL
			   WHERE NOT EXISTS (SELECT 1 FROM public_redactions r WHERE r.streamer_id = $2 AND r.participant_id = f.participant_id)
			) x WHERE n <= $3 ORDER BY lot_id, n`
	participantsSQL = `
		SELECT p.nickname, t.bids, t.auctions, t.wins
		  FROM (SELECT hp.participant_id, sum(hp.bids)::int AS bids, count(*)::int AS auctions,
		               (count(*) FILTER (WHERE hp.won))::int AS wins
		          FROM history_participants hp
		          JOIN auctions a ON a.id = hp.auction_id AND NOT a.public_hidden
		         WHERE hp.streamer_id = $1 AND NOT hp.staff AND hp.ended_at >= now() - interval '` + publicWindow + `'
		           AND ($2::text = '' OR hp.auction_type = $2)
		         GROUP BY hp.participant_id) t
		  JOIN participants p ON p.id = t.participant_id AND p.erased_at IS NULL
		 WHERE NOT EXISTS (SELECT 1 FROM public_redactions r WHERE r.streamer_id = $1 AND r.participant_id = t.participant_id)
		 ORDER BY t.bids DESC, t.auctions DESC, p.nickname, t.participant_id LIMIT $3`
	popularLotsSQL = `
		WITH lots AS (
		  SELECT hl.auction_id, hl.lot_id, hl.number, hl.lot_key, hl.name, hl.links, hl.exclusive, hl.won, hl.ended_at, hl.bidder_ids,
		         EXISTS (SELECT 1 FROM public_redactions r WHERE r.kind = 'lot' AND r.auction_id = hl.auction_id AND r.lot_id = hl.lot_id) AS hidden
		    FROM history_lots hl JOIN auctions a ON a.id = hl.auction_id AND NOT a.public_hidden
		   WHERE hl.streamer_id = $1 AND hl.type = $2 AND hl.ended_at >= now() - interval '` + publicWindow + `'),
		bidders AS (
		  SELECT d.lot_key, count(*)::int AS bidders
		    FROM (SELECT DISTINCT lot_key, pid FROM (SELECT lot_key, unnest(bidder_ids) AS pid FROM lots) u) d
		   GROUP BY d.lot_key)
		SELECT l.lot_key,
		       (array_agg(l.name ORDER BY l.ended_at DESC, l.auction_id DESC, l.number) FILTER (WHERE NOT l.hidden))[1],
		       (array_agg(l.links ORDER BY l.ended_at DESC, l.auction_id DESC, l.number) FILTER (WHERE NOT l.hidden))[1],
		       (array_agg(l.exclusive ORDER BY l.ended_at DESC, l.auction_id DESC, l.number) FILTER (WHERE NOT l.hidden))[1],
		       count(DISTINCT l.auction_id)::int AS auctions, (count(*) FILTER (WHERE l.won))::int AS wins,
		       COALESCE(max(b.bidders), 0)::int AS bidders
		  FROM lots l LEFT JOIN bidders b USING (lot_key)
		 GROUP BY l.lot_key
		HAVING bool_or(NOT l.hidden)
		 ORDER BY auctions DESC, bidders DESC, wins DESC, l.lot_key LIMIT $3`
)
