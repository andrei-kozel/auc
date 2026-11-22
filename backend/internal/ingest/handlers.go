package ingest

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"auc/backend/internal/auction"
	"auc/backend/internal/auth"
	"auc/backend/internal/engine"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db"
	"auc/backend/internal/platform/httpx"
)

// Bounds of the redemptions routes (m3-design §6.6, §7.2).
const (
	listLimit     = 50
	maxActionIDs  = 500
	SettleLimit   = 9_999 // rows per settle request (SPEC)
	refundPerCall = auction.MaxRefundIDs
)

// Handlers serve /api/v1/redemptions and /api/v1/auctions/{id}/redemptions (httpapi
// RedemptionHandlers). Mounted behind auth.RequireUser; the router applies the rate limits.
type Handlers struct{ s *Service }

// Handlers returns the HTTP handlers.
func (s *Service) Handlers() *Handlers { return &Handlers{s: s} }

func userID(w http.ResponseWriter, r *http.Request) (string, bool) {
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, dto.CodeUnauthorized, "log in first")
	}
	return u.ID, ok
}

func (h *Handlers) unavailable(w http.ResponseWriter, r *http.Request, op string, err error) {
	if r.Context().Err() != nil {
		// The client went away (navigation, an aborted refetch): nobody reads the answer.
		h.s.log.DebugContext(r.Context(), "redemptions: "+op+": request canceled", "err", err, "request_id", httpx.RequestID(r.Context()))
		return
	}
	h.s.log.ErrorContext(r.Context(), "redemptions: "+op, "err", err, "request_id", httpx.RequestID(r.Context()))
	w.Header().Set("Retry-After", "1")
	httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "try again")
}

// engineError answers an engine error like the commands endpoint.
func (h *Handlers) engineError(w http.ResponseWriter, r *http.Request, err error) {
	status, body := engine.ErrorResponse(err)
	if r.Context().Err() != nil {
		return // the client went away
	}
	if status >= 500 {
		h.s.log.ErrorContext(r.Context(), "redemptions: engine", "err", err, "request_id", httpx.RequestID(r.Context()))
		w.Header().Set("Retry-After", "1")
	}
	httpx.WriteJSON(w, status, body)
}

// cursor is the keyset position of the recent/unsettled lists (received_at DESC, id DESC).
func encodeCursor(at time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(at.UTC().Format(time.RFC3339Nano) + "|" + id))
}

func decodeCursor(s string) (time.Time, string, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return time.Time{}, "", false
	}
	ts, id, ok := strings.Cut(string(raw), "|")
	if !ok {
		return time.Time{}, "", false
	}
	at, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil || uuid.Validate(id) != nil {
		return time.Time{}, "", false
	}
	return at, id, true
}

// unsettledWhere selects open redemptions of ended auctions (alias i = inbox, a = auctions).
const unsettledWhere = `i.state = 'delivered' AND i.redemption_status = 'unfulfilled' AND i.status_wanted IS NULL
	AND a.status = 'ended'`

// List handles GET /api/v1/redemptions?view=unsettled|recent&cursor=&limit= (newest first).
func (h *Handlers) List(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	view := q.Get("view")
	if view == "" {
		view = dto.RedemptionViewRecent
	}
	if view != dto.RedemptionViewRecent && view != dto.RedemptionViewUnsettled {
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeInvalid, "view must be unsettled or recent")
		return
	}
	limit := listLimit
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > listLimit {
			httpx.WriteError(w, http.StatusBadRequest, dto.CodeInvalid, fmt.Sprintf("limit must be between 1 and %d", listLimit))
			return
		}
		limit = n
	}
	var (
		afterAt time.Time
		afterID *string // nil: the first page
	)
	if c := q.Get("cursor"); c != "" {
		at, id, ok := decodeCursor(c)
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, dto.CodeInvalid, "bad cursor")
			return
		}
		afterAt, afterID = at, &id
	}
	where := "TRUE"
	if view == dto.RedemptionViewUnsettled {
		where = unsettledWhere
	}
	rows, err := h.s.opts.Pool.Query(r.Context(), `
		SELECT i.id::text, i.source, p.nickname, coalesce(t.message, ''), i.amount, i.received_at, i.state,
		       coalesce(i.reason, ''), coalesce(i.auction_id::text, ''), coalesce(a.name, ''), i.redemption_status,
		       coalesce(i.status_wanted, ''), coalesce(i.status_error, '')
		  FROM inbox i
		  JOIN participants p ON p.id = i.participant_id
		  LEFT JOIN bid_texts t ON t.bid_id = i.id
		  LEFT JOIN auctions a ON a.id = i.auction_id
		 WHERE i.streamer_id = $1 AND (`+where+`)
		   AND ($2::uuid IS NULL OR (i.received_at, i.id) < ($3, $2::uuid))
		 ORDER BY i.received_at DESC, i.id DESC
		 LIMIT $4`, uid, afterID, afterAt, limit+1)
	if err != nil {
		h.unavailable(w, r, "list", err)
		return
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (dto.Redemption, error) {
		var it dto.Redemption
		err := row.Scan(&it.ID, &it.Source, &it.Nickname, &it.Message, &it.Amount, &it.ReceivedAt, &it.State,
			&it.Reason, &it.AuctionID, &it.AuctionName, &it.Status, &it.Wanted, &it.StatusError)
		return it, err
	})
	if err != nil {
		h.unavailable(w, r, "list", err)
		return
	}
	out := dto.RedemptionList{Items: items}
	if len(items) > limit {
		out.Items = items[:limit]
		last := out.Items[limit-1]
		out.NextCursor = encodeCursor(last.ReceivedAt, last.ID)
	}
	if out.Items == nil {
		out.Items = []dto.Redemption{}
	}
	if err := h.s.opts.Pool.QueryRow(r.Context(), `
		SELECT count(*) FROM inbox i JOIN auctions a ON a.id = i.auction_id
		 WHERE i.streamer_id = $1 AND `+unsettledWhere, uid).Scan(&out.Unsettled); err != nil {
		h.unavailable(w, r, "list", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// Actions handles POST /api/v1/redemptions/actions {action, ids} (m3-design §6.6).
func (h *Handlers) Actions(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}
	var body dto.RedemptionAction
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteDecodeError(w, err)
		return
	}
	if body.Action != dto.RedemptionAccept && body.Action != dto.RedemptionRefund {
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeInvalid, "action must be accept or refund")
		return
	}
	if len(body.IDs) == 0 || len(body.IDs) > maxActionIDs {
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeInvalid, fmt.Sprintf("ids must hold 1 to %d ids", maxActionIDs))
		return
	}
	ids := make([]string, 0, len(body.IDs))
	for _, id := range body.IDs {
		if uuid.Validate(id) != nil {
			httpx.WriteError(w, http.StatusBadRequest, dto.CodeInvalid, "ids must be inbox ids")
			return
		}
		id = strings.ToLower(id)
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	res, err := h.s.act(r.Context(), uid, body.Action, ids)
	if err != nil {
		var ee *engineErr
		if errors.As(err, &ee) {
			h.engineError(w, r, ee.err)
			return
		}
		h.unavailable(w, r, "actions", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

// engineErr marks an error of the engine (answered with its own status).
type engineErr struct{ err error }

func (e *engineErr) Error() string { return e.err.Error() }
func (e *engineErr) Unwrap() error { return e.err }

// act applies an accept or refund to the user's rows by the table of m3-design §6.6.
func (s *Service) act(ctx context.Context, uid, action string, ids []string) (dto.RedemptionActionResult, error) {
	res := dto.RedemptionActionResult{Skipped: []dto.RedemptionSkip{}}
	rows, err := s.opts.Pool.Query(ctx, `
		SELECT i.id::text, i.state, i.redemption_status, coalesce(i.status_wanted, ''),
		       coalesce(i.auction_id::text, ''), coalesce(a.status, '')
		  FROM inbox i LEFT JOIN auctions a ON a.id = i.auction_id
		 WHERE i.streamer_id = $1 AND i.id = ANY($2::uuid[])`, uid, ids)
	if err != nil {
		return res, err
	}
	type row struct{ id, state, status, wanted, auctionID, auctionStatus string }
	found, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		err := r.Scan(&x.id, &x.state, &x.status, &x.wanted, &x.auctionID, &x.auctionStatus)
		return x, err
	})
	if err != nil {
		return res, err
	}
	byID := map[string]row{}
	for _, x := range found {
		byID[x.id] = x
	}
	var direct []string                  // ended auctions: set status_wanted
	liveRefunds := map[string][]string{} // auction → inbox ids to refund through the engine
	var liveOrder []string
	for _, id := range ids {
		x, ok := byID[id]
		switch {
		case !ok:
			res.Skipped = append(res.Skipped, dto.RedemptionSkip{ID: id, Reason: dto.SkipNotFound})
		case x.state == dto.RedemptionPending || x.wanted != "":
			res.Skipped = append(res.Skipped, dto.RedemptionSkip{ID: id, Reason: dto.SkipInProgress})
		case x.state == dto.RedemptionDropped || x.status != dto.StatusUnfulfilled:
			res.Skipped = append(res.Skipped, dto.RedemptionSkip{ID: id, Reason: dto.SkipSettled})
		case x.auctionStatus == "live" && action == dto.RedemptionAccept:
			res.Skipped = append(res.Skipped, dto.RedemptionSkip{ID: id, Reason: dto.SkipLiveAuction})
		case x.auctionStatus == "live":
			if _, seen := liveRefunds[x.auctionID]; !seen {
				liveOrder = append(liveOrder, x.auctionID)
			}
			liveRefunds[x.auctionID] = append(liveRefunds[x.auctionID], id)
		default:
			direct = append(direct, id)
		}
	}
	if len(direct) > 0 {
		wanted := dto.StatusFulfilled
		if action == dto.RedemptionRefund {
			wanted = dto.StatusCanceled
		}
		done, err := s.want(ctx, s.opts.Pool, uid, direct, wanted)
		if err != nil {
			return res, err
		}
		if action == dto.RedemptionRefund {
			res.Refunded += len(done)
		} else {
			res.Accepted += len(done)
		}
		// Rows that changed between the read and the update are in progress elsewhere.
		for _, id := range direct {
			if !slices.Contains(done, id) {
				res.Skipped = append(res.Skipped, dto.RedemptionSkip{ID: id, Reason: dto.SkipInProgress})
			}
		}
	}
	// Refunds of bids in the live auction: the same as removing them on the board with
	// "Refund points" (the commit sets status_wanted and the engine's hook applies it). A
	// failure after some chunks committed reports those with the rest skipped as failed.
	committed := false
	for ai, auctionID := range liveOrder {
		list := liveRefunds[auctionID]
		for len(list) > 0 {
			n := min(len(list), refundPerCall)
			_, err := s.engine.SubmitCommand(ctx, uid, auctionID, uuid.NewString(), auction.RefundCommand(list[:n]))
			var sk *engine.RedemptionsSkippedError
			if errors.As(err, &sk) {
				// Committed; some ids were not refunded (not in this auction, another status
				// already wanted, or settled at Twitch). Never retried.
				res.Skipped = append(res.Skipped, sk.Skipped...)
				res.Refunded += n - len(sk.Skipped)
				committed = true
				list = list[n:]
				continue
			}
			if err != nil {
				if !committed && res.Refunded == 0 && res.Accepted == 0 {
					return res, &engineErr{err: err} // nothing changed: the plain error
				}
				_, body := engine.ErrorResponse(err)
				res.Error = body.Code
				for _, id := range list {
					res.Skipped = append(res.Skipped, dto.RedemptionSkip{ID: id, Reason: dto.SkipFailed})
				}
				for _, later := range liveOrder[ai+1:] {
					for _, id := range liveRefunds[later] {
						res.Skipped = append(res.Skipped, dto.RedemptionSkip{ID: id, Reason: dto.SkipFailed})
					}
				}
				s.log.WarnContext(ctx, "redemptions: a live refund failed part way", "err", err)
				if len(direct) > 0 {
					s.RedemptionsWanted(uid)
				}
				return res, nil
			}
			res.Refunded += n
			committed = true
			list = list[n:]
		}
	}
	if len(direct) > 0 {
		s.RedemptionsWanted(uid)
	}
	return res, nil
}

// want sets status_wanted on the rows of ids that are still open (delivered, unfulfilled,
// nothing in progress) and returns the ids it changed.
func (s *Service) want(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, uid string, ids []string, wanted string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := q.Query(ctx, `
		UPDATE inbox SET status_wanted = $3, status_requested_by = $1, status_requested_at = now(), status_error = NULL
		 WHERE streamer_id = $1 AND id = ANY($2::uuid[]) AND state = 'delivered'
		   AND redemption_status = 'unfulfilled' AND status_wanted IS NULL
		RETURNING id::text`, uid, ids, wanted)
	if err != nil {
		return nil, fmt.Errorf("ingest: want: %w", err)
	}
	done, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("ingest: want: %w", err)
	}
	return done, nil
}

// endedAuction loads an auction of the user for the settle routes; ok is false when it
// answered (404 or 409 not_ended).
func (h *Handlers) endedAuction(w http.ResponseWriter, r *http.Request, uid string) (string, bool) {
	id := r.PathValue("id")
	if uuid.Validate(id) != nil {
		httpx.WriteError(w, http.StatusNotFound, dto.CodeAuctionNotFound, "auction not found")
		return "", false
	}
	var status string
	err := h.s.opts.Pool.QueryRow(r.Context(), `SELECT status FROM auctions WHERE id = $1 AND streamer_id = $2`, id, uid).Scan(&status)
	if db.IsNoRows(err) {
		httpx.WriteError(w, http.StatusNotFound, dto.CodeAuctionNotFound, "auction not found")
		return "", false
	}
	if err != nil {
		h.unavailable(w, r, "load auction", err)
		return "", false
	}
	if status != "ended" {
		httpx.WriteError(w, http.StatusConflict, dto.CodeNotEnded, "the auction has not ended")
		return "", false
	}
	return id, true
}

// openRow is an open redemption of an ended auction.
type openRow struct {
	id       string
	amount   int64
	nickname string
}

// openRows returns the auction's open redemptions, oldest first, at most limit (0 = all),
// and their total count. The streamer id lets both queries use inbox_unsettled_idx (M3
// review L7).
func (s *Service) openRows(ctx context.Context, streamerID, auctionID string, limit int) ([]openRow, int, error) {
	q := `
		SELECT i.id::text, i.amount, p.nickname
		  FROM inbox i JOIN participants p ON p.id = i.participant_id
		 WHERE i.streamer_id = $1 AND i.auction_id = $2
		   AND i.state = 'delivered' AND i.redemption_status = 'unfulfilled' AND i.status_wanted IS NULL
		 ORDER BY i.received_at, i.id`
	args := []any{streamerID, auctionID}
	if limit > 0 {
		q += ` LIMIT $3`
		args = append(args, limit)
	}
	rows, err := s.opts.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, 0, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (openRow, error) {
		var o openRow
		err := r.Scan(&o.id, &o.amount, &o.nickname)
		return o, err
	})
	if err != nil {
		return nil, 0, err
	}
	total := len(out)
	if limit > 0 && len(out) == limit {
		if err := s.opts.Pool.QueryRow(ctx, `
			SELECT count(*) FROM inbox
			 WHERE streamer_id = $1 AND auction_id = $2
			   AND state = 'delivered' AND redemption_status = 'unfulfilled' AND status_wanted IS NULL`,
			streamerID, auctionID).Scan(&total); err != nil {
			return nil, 0, err
		}
	}
	return out, total, nil
}

func group(f auction.SettleFlags, ok bool) string {
	switch {
	case ok && f.Winner:
		return dto.SettleGroupWinner
	case ok && f.First:
		return dto.SettleGroupFirst
	}
	return dto.SettleGroupOther
}

// Preview handles GET /api/v1/auctions/{id}/redemptions → dto.SettlePreview.
func (h *Handlers) Preview(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}
	auctionID, ok := h.endedAuction(w, r, uid)
	if !ok {
		return
	}
	rows, total, err := h.s.openRows(r.Context(), uid, auctionID, 0)
	if err != nil {
		h.unavailable(w, r, "preview", err)
		return
	}
	flags, winner, err := h.s.engine.RedemptionGroups(r.Context(), uid, auctionID)
	if err != nil {
		h.engineError(w, r, err)
		return
	}
	out := dto.SettlePreview{AuctionID: auctionID, Count: total, Limit: SettleLimit,
		HasWinner: winner != nil && winner.LotID != ""}
	groups := map[string]*dto.SettleGroupSummary{}
	for _, name := range []string{dto.SettleGroupWinner, dto.SettleGroupFirst, dto.SettleGroupOther} {
		groups[name] = &dto.SettleGroupSummary{Group: name}
	}
	for _, row := range rows {
		f, ok := flags[row.id]
		g := groups[group(f, ok)]
		g.Count++
		g.Amount += row.amount
		if row.amount > g.TopAmount {
			g.TopAmount, g.TopNickname = row.amount, row.nickname
		}
	}
	for _, name := range []string{dto.SettleGroupWinner, dto.SettleGroupFirst, dto.SettleGroupOther} {
		out.Groups = append(out.Groups, *groups[name])
	}
	for _, mode := range dto.SettleModes {
		m := dto.SettleModeSummary{Mode: mode}
		for _, row := range rows {
			if settleAccepts(mode, flags[row.id]) {
				m.Accepted++
				m.AcceptedAmount += row.amount
			} else {
				m.Refunded++
				m.RefundedAmount += row.amount
			}
		}
		out.Modes = append(out.Modes, m)
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// settleAccepts reports whether a settle mode accepts (true) or refunds a redemption with
// these flags (m3-design §6.6). Preview and Settle share it so the preview is exact.
func settleAccepts(mode string, f auction.SettleFlags) bool {
	switch mode {
	case dto.SettleAcceptAll:
		return true
	case dto.SettleRefundAllExceptWinner:
		return f.Winner
	case dto.SettleRefundAllExceptFirst:
		return f.First
	}
	return false
}

// Settle handles POST /api/v1/auctions/{id}/redemptions/settle {mode} → dto.SettleResult.
func (h *Handlers) Settle(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}
	var body dto.SettleRequest
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteDecodeError(w, err)
		return
	}
	switch body.Mode {
	case dto.SettleAcceptAll, dto.SettleRefundAll, dto.SettleRefundAllExceptWinner, dto.SettleRefundAllExceptFirst:
	default:
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeInvalid, "mode must be acceptAll, refundAll, refundAllExceptWinner or refundAllExceptFirst")
		return
	}
	auctionID, ok := h.endedAuction(w, r, uid)
	if !ok {
		return
	}
	var flags map[string]auction.SettleFlags
	if body.Mode == dto.SettleRefundAllExceptWinner || body.Mode == dto.SettleRefundAllExceptFirst {
		var winner *auction.Winner
		var err error
		flags, winner, err = h.s.engine.RedemptionGroups(r.Context(), uid, auctionID)
		if err != nil {
			h.engineError(w, r, err)
			return
		}
		if body.Mode == dto.SettleRefundAllExceptWinner && (winner == nil || winner.LotID == "") {
			httpx.WriteError(w, http.StatusBadRequest, dto.CodeInvalid, "the auction ended without a winner")
			return
		}
	}
	rows, _, err := h.s.openRows(r.Context(), uid, auctionID, SettleLimit)
	if err != nil {
		h.unavailable(w, r, "settle", err)
		return
	}
	var accept, refund []string
	for _, row := range rows {
		if settleAccepts(body.Mode, flags[row.id]) {
			accept = append(accept, row.id)
		} else {
			refund = append(refund, row.id)
		}
	}
	// Both statuses in one transaction: a failure leaves nothing half done behind a 503 (M3
	// review L6).
	var res dto.SettleResult
	err = db.InTx(r.Context(), h.s.opts.Pool, func(tx pgx.Tx) error {
		accepted, err := h.s.want(r.Context(), tx, uid, accept, dto.StatusFulfilled)
		if err != nil {
			return err
		}
		refunded, err := h.s.want(r.Context(), tx, uid, refund, dto.StatusCanceled)
		if err != nil {
			return err
		}
		res.Accepted, res.Refunded = len(accepted), len(refunded)
		return nil
	})
	if err != nil {
		h.unavailable(w, r, "settle", err)
		return
	}
	if res.Accepted+res.Refunded > 0 {
		h.s.RedemptionsWanted(uid)
	}
	_, res.Remaining, err = h.s.openRows(r.Context(), uid, auctionID, 1)
	if err != nil {
		h.unavailable(w, r, "settle", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}
