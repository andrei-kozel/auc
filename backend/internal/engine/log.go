package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
)

// The event log (M4-04, m4-design §4.2, §7.2): newest first, paged by seq, filtered by actor
// and category. Names are joined at read time (P4): actors from user_logins, bidders from
// participants; lots from the state and the events. Read by the streamer and any active
// moderator (canRead); bid amounts are masked without View amounts.

// Log page sizes.
const (
	DefaultLogLimit = 50
	MaxLogLimit     = 50
)

// LogQuery is one page request of the log. Before 0 starts at the newest event. Actor is ""
// (everyone), "integration", "system", "streamer:<user id>" or "moderator:<user id>".
// Categories are auction.Category names; none means all.
type LogQuery struct {
	Before     int64
	Limit      int
	Actor      string
	Categories []string
}

// logFilter is a validated LogQuery.
type logFilter struct {
	before  int64
	limit   int
	kind    string
	actorID string
	types   []string // nil = every type
}

func parseLogQuery(q LogQuery) (logFilter, error) {
	f := logFilter{before: q.Before, limit: q.Limit}
	if f.before < 0 {
		return f, badRequest("before must not be negative")
	}
	if f.before == 0 {
		f.before = 1<<63 - 1
	}
	switch {
	case f.limit == 0:
		f.limit = DefaultLogLimit
	case f.limit < 0 || f.limit > MaxLogLimit:
		return f, badRequest("limit must be 1..%d", MaxLogLimit)
	}
	switch kind, id, _ := strings.Cut(q.Actor, ":"); auction.ActorKind(kind) {
	case "":
	case auction.ActorIntegration, auction.ActorSystem, auction.ActorAI:
		if id != "" {
			return f, badRequest("actor %s takes no id", kind)
		}
		f.kind = kind
	case auction.ActorStreamer, auction.ActorModerator:
		if !uuidPattern.MatchString(id) {
			return f, badRequest("actor must be streamer:<id> or moderator:<id>")
		}
		f.kind, f.actorID = kind, id
	default:
		return f, badRequest("unknown actor %q", q.Actor)
	}
	if len(q.Categories) > 0 {
		cats := make([]auction.Category, 0, len(q.Categories))
		for _, c := range q.Categories {
			cat, ok := auction.ParseCategory(c)
			if !ok {
				return f, badRequest("unknown category %q", c)
			}
			cats = append(cats, cat)
		}
		types := auction.TypesIn(cats) // every category has event types
		f.types = make([]string, len(types))
		for i, t := range types {
			f.types[i] = string(t)
		}
	}
	return f, nil
}

// logRow is one event of a log page with its stored columns.
type logRow struct {
	event       auction.Event
	cmdSeq      int64 // 0 when the event predates cmd_seq
	userID      string
	clientCmdID string
}

// Log returns one page of the auction's event log for userID.
func (e *Engine) Log(ctx context.Context, userID, auctionID string, q LogQuery) (dto.EventLog, error) {
	f, err := parseLogQuery(q)
	if err != nil {
		return dto.EventLog{}, err
	}
	var (
		aud     audience
		lots    map[string]dto.LogLot
		upToSeq int64
	)
	err = e.withState(ctx, userID, auctionID, canRead, func(s *auction.Auction, _ *view, r reader) {
		aud = audienceOf(r.who)
		upToSeq = s.Seq
		lots = make(map[string]dto.LogLot, len(s.Lots))
		for _, l := range s.Lots {
			lots[l.ID] = dto.LogLot{Number: l.Number, Name: l.Name}
		}
	})
	if err != nil {
		return dto.EventLog{}, err // as State: f may still run after a timeout, lots is not read
	}
	out := dto.EventLog{Items: []dto.LogEntry{}, People: map[string]string{}, Lots: lots}
	// Bound the log page and undo lookups to the sequence visible at authorization so events
	// committed after a concurrent grant downgrade or auction end cannot leak into this read.
	if upToSeq < 1<<63-1 && f.before > upToSeq+1 {
		f.before = upToSeq + 1
	}
	rows, err := e.st.logPage(ctx, auctionID, f)
	if err != nil {
		return dto.EventLog{}, err
	}
	if len(rows) > f.limit {
		rows = rows[:f.limit]
		out.NextBefore = rows[f.limit-1].event.Seq
	}
	if len(rows) == 0 {
		return out, nil
	}
	undone, rolledBack, err := e.st.undoneSince(ctx, auctionID, rows[len(rows)-1].event.Seq, upToSeq)
	if err != nil {
		return dto.EventLog{}, err
	}
	events := make([]auction.Event, len(rows))
	userIDs := map[string]bool{}
	refLotIDs := map[string]bool{}
	for i, r := range rows {
		ev := r.event
		events[i] = ev
		changes := auction.Describe(ev)
		if aud == audienceMasked {
			changes = dto.MaskChanges(changes)
		}
		out.Items = append(out.Items, dto.LogEntry{
			Seq: ev.Seq, CmdSeq: legacyCmdSeq(rows, i), Type: string(ev.Type),
			Category: string(auction.CategoryOf(ev.Type)), At: ev.At,
			Actor:     dto.EventActor{Kind: string(ev.Actor.Kind), ID: ev.Actor.ID},
			Causation: ev.Causation, Changes: changes, Undoable: auction.Undoable(ev),
			UndoneBy: undone[ev.Seq], RolledBackBy: rolledBack.by(ev.Seq, undone),
		})
		if (ev.Actor.Kind == auction.ActorStreamer || ev.Actor.Kind == auction.ActorModerator) && ev.Actor.ID != "" {
			userIDs[ev.Actor.ID] = true
		}
		for _, l := range auction.LotsIn(ev) { // newest first: the latest known name wins
			if _, ok := out.Lots[l.ID]; !ok {
				out.Lots[l.ID] = dto.LogLot{Number: l.Number, Name: l.Name}
			}
		}
		for _, id := range auction.LotIDsIn(ev) {
			refLotIDs[id] = true
		}
	}
	// Resolve historical lot labels for deleted/merged lots referenced on a filtered page
	// (e.g., bids category excluding LotAdded/LotDeleted). Current-state labels stay intact.
	missingLots := map[string]bool{}
	for id := range refLotIDs {
		if _, ok := out.Lots[id]; !ok {
			missingLots[id] = true
		}
	}
	if len(missingLots) > 0 {
		if err := e.st.lotLabels(ctx, auctionID, upToSeq, missingLots, out.Lots); err != nil {
			return dto.EventLog{}, err
		}
	}
	ids := make([]string, 0, len(userIDs))
	for id := range userIDs {
		ids = append(ids, id)
	}
	if err := e.st.userNames(ctx, onlyUUIDs(ids), out.People); err != nil {
		return dto.EventLog{}, err
	}
	pids, _ := viewKeys(&auction.Auction{}, tailBids(events))
	nicks, err := e.st.names(ctx, onlyUUIDs(pids))
	if err != nil {
		return dto.EventLog{}, err
	}
	for id, n := range nicks {
		out.People[id] = n
	}
	return out, nil
}

// legacyCmdSeq is rows[i]'s cmd_seq, or for an event written before M4 (no cmd_seq) the
// first seq of the run of consecutive events with the same submitter and clientCmdId on this
// page (a command's events are consecutive). rows are newest first.
func legacyCmdSeq(rows []logRow, i int) int64 {
	r := rows[i]
	if r.cmdSeq != 0 {
		return r.cmdSeq
	}
	if r.clientCmdID == "" {
		return r.event.Seq
	}
	first := r.event.Seq
	for j := i + 1; j < len(rows); j++ {
		o := rows[j]
		if o.cmdSeq != 0 || o.clientCmdID != r.clientCmdID || o.userID != r.userID || o.event.Seq != first-1 {
			break
		}
		first = o.event.Seq
	}
	return first
}

// --- SQL --------------------------------------------------------------------------------

// logPage returns up to f.limit+1 events with seq < f.before matching the filter, newest
// first. One auction's log is read by primary-key range; the actor filter can use
// auction_events_actor_idx (m4-design §5).
func (s *store) logPage(ctx context.Context, auctionID string, f logFilter) ([]logRow, error) {
	var actorID *string
	if f.actorID != "" {
		actorID = &f.actorID
	}
	rows, err := s.pool.Query(ctx, `
		SELECT data, COALESCE(cmd_seq, 0), COALESCE(client_user_id::text, ''), COALESCE(client_cmd_id, '')
		  FROM auction_events
		 WHERE auction_id = $1 AND seq < $2
		   AND ($3 = '' OR actor_kind = $3)
		   AND ($4::uuid IS NULL OR actor_id = $4::uuid)
		   AND ($5::text[] IS NULL OR type = ANY($5::text[]))
		 ORDER BY seq DESC LIMIT $6`, auctionID, f.before, f.kind, actorID, f.types, f.limit+1)
	if err != nil {
		return nil, fmt.Errorf("engine: load log: %w", err)
	}
	var (
		out []logRow
		raw []byte
		r   logRow
	)
	_, err = pgx.ForEachRow(rows, []any{&raw, &r.cmdSeq, &r.userID, &r.clientCmdID}, func() error {
		if err := json.Unmarshal(raw, &r.event); err != nil {
			return fmt.Errorf("decode event: %w", err)
		}
		out = append(out, r)
		r = logRow{}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("engine: load log: %w", err)
	}
	return out, nil
}

// undoneSince maps each event with from ≤ seq ≤ upTo that an undo marked to the seq of
// that UndoApplied, and returns the rollbacks in (from, upTo]. An undo or a rollback always
// comes after the events it reverts, so only those in (from, upTo] matter.
func (s *store) undoneSince(ctx context.Context, auctionID string, from, upTo int64) (map[int64]int64, rollbackRanges, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT data FROM auction_events
		 WHERE auction_id = $1 AND seq > $2 AND seq <= $3 AND type = ANY($4::text[])
		 ORDER BY seq`,
		auctionID, from, upTo, []string{string(auction.EventUndoApplied), string(auction.EventRolledBack)})
	if err != nil {
		return nil, nil, fmt.Errorf("engine: load undos: %w", err)
	}
	out := map[int64]int64{}
	var rbs rollbackRanges
	var raw []byte
	_, err = pgx.ForEachRow(rows, []any{&raw}, func() error {
		var ev auction.Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			return fmt.Errorf("decode event: %w", err)
		}
		switch p := ev.Payload.(type) {
		case auction.UndoApplied:
			for _, t := range p.Targets {
				if t >= from {
					out[t] = ev.Seq
				}
			}
		case auction.RolledBack:
			rbs = append(rbs, rollbackRange{seq: ev.Seq, toSeq: p.ToSeq, fromSeq: p.FromSeq})
		}
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("engine: load undos: %w", err)
	}
	return out, rbs, nil
}

// rollbackRange is a RolledBack at seq that reverted the events (toSeq, fromSeq].
type rollbackRange struct{ seq, toSeq, fromSeq int64 }

// rollbackRanges are the rollbacks of a log page, oldest first.
type rollbackRanges []rollbackRange

// by is the seq of the earliest rollback that is not undone and holds seq in its range (the
// one an undo of seq is referred to, as auction.checkNotRolledBack), or 0.
func (rs rollbackRanges) by(seq int64, undone map[int64]int64) int64 {
	for _, r := range rs {
		if undone[r.seq] == 0 && seq > r.toSeq && seq <= r.fromSeq {
			return r.seq
		}
	}
	return 0
}

// lotLabels resolves missing lot IDs from lot-carrying events up to upTo (newest first),
// stopping as soon as every missing ID is found. Existing entries in out are preserved.
func (s *store) lotLabels(ctx context.Context, auctionID string, upTo int64, missing map[string]bool, out map[string]dto.LogLot) error {
	rows, err := s.pool.Query(ctx, `
		SELECT data FROM auction_events
		 WHERE auction_id = $1 AND seq <= $2 AND type = ANY($3::text[])
		 ORDER BY seq DESC`, auctionID, upTo, auction.LotLabelEventTypes)
	if err != nil {
		return fmt.Errorf("engine: load lot labels: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return fmt.Errorf("engine: load lot labels: %w", err)
		}
		var ev auction.Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			return fmt.Errorf("engine: load lot labels: decode event: %w", err)
		}
		for _, l := range auction.LotsIn(ev) {
			if missing[l.ID] {
				out[l.ID] = dto.LogLot{Number: l.Number, Name: l.Name}
				delete(missing, l.ID)
			}
		}
		if len(missing) == 0 {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("engine: load lot labels: %w", err)
	}
	return nil
}

// userNames adds each user's latest login display name to out. A deleted user has none and
// is left out: the client shows "Deleted user".
func (s *store) userNames(ctx context.Context, ids []string, out map[string]string) error {
	if len(ids) == 0 {
		return nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT ON (user_id) user_id::text, display_name FROM user_logins
		 WHERE user_id = ANY($1::uuid[]) ORDER BY user_id, last_login_at DESC`, ids)
	if err != nil {
		return fmt.Errorf("engine: load user names: %w", err)
	}
	var id, name string
	_, err = pgx.ForEachRow(rows, []any{&id, &name}, func() error { out[id] = name; return nil })
	if err != nil {
		return fmt.Errorf("engine: load user names: %w", err)
	}
	return nil
}
