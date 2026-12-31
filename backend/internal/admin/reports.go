package admin

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"auc/backend/internal/admin/audit"
	"auc/backend/internal/auth"
	"auc/backend/internal/cdn"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db"
	"auc/backend/internal/platform/httpx"
)

const (
	reportGroupsPage  = 50
	maxResolveIDs     = 200
	reportStatusOpen  = "open"
	reportStatusAct   = "actioned"
	reportStatusDism  = "dismissed"
	reportQueryOpen   = "open"
	reportQueryClosed = "closed"
)

// groupCursor is "unix-nanos|key", base64url.
func encodeGroupCursor(at time.Time, key string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(at.UnixNano(), 10) + "|" + key))
}

func decodeGroupCursor(s string) (time.Time, string, bool) {
	if s == "" || len(s) > 128 {
		return time.Time{}, "", false
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return time.Time{}, "", false
	}
	ns, key, ok := strings.Cut(string(b), "|")
	n, err := strconv.ParseInt(ns, 10, 64)
	if !ok || err != nil || len(key) != 32 {
		return time.Time{}, "", false
	}
	return time.Unix(0, n), key, true
}

// groupSQL groups reports by target: streamer, kind, auction, lot number, lower-cased text.
// Open groups come oldest first (a queue); closed ones newest first.
const groupSQL = `WITH g AS (
	SELECT md5(COALESCE(streamer_id::text, '') || '|' || target_kind || '|' || COALESCE(auction_id::text, '') || '|' ||
	           COALESCE(lot_number::text, '') || '|' || COALESCE(lower(target_text), '')) AS key,
	       streamer_id, target_kind, auction_id, lot_number, min(target_text) AS text, count(*) AS n,
	       count(*) FILTER (WHERE category = 'offensive') AS offensive,
	       count(*) FILTER (WHERE category = 'impersonation') AS impersonation,
	       count(*) FILTER (WHERE category = 'other') AS other,
	       min(created_at) AS first_at, max(created_at) AS last_at,
	       array_agg(id::text ORDER BY created_at, id) AS ids
	  FROM reports WHERE (status = 'open') = $1
	 GROUP BY streamer_id, target_kind, auction_id, lot_number, lower(target_text))
SELECT g.key, COALESCE(st.handle, ''), g.target_kind, COALESCE(g.auction_id::text, ''), g.lot_number,
       COALESCE(g.text, ''), g.n, g.offensive, g.impersonation, g.other, g.first_at, g.last_at, g.ids
  FROM g LEFT JOIN streamers st ON st.user_id = g.streamer_id`

// Reports is GET /admin/api/reports?status=open|closed&cursor=, audited as report.list.
func (h *Handlers) Reports(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	status := q.Get("status")
	if status == "" {
		status = reportQueryOpen
	}
	if status != reportQueryOpen && status != reportQueryClosed {
		invalid(w, "status must be open or closed")
		return
	}
	open := status == reportQueryOpen
	var cAt *time.Time
	var cKey string
	if c := q.Get("cursor"); c != "" {
		at, key, ok := decodeGroupCursor(c)
		if !ok {
			invalid(w, "bad cursor")
			return
		}
		cAt, cKey = &at, key
	}
	sql := groupSQL + ` WHERE $2::timestamptz IS NULL OR (g.first_at, g.key) > ($2, $3) ORDER BY g.first_at, g.key LIMIT $4`
	if !open {
		sql = groupSQL + ` WHERE $2::timestamptz IS NULL OR (g.last_at, g.key) < ($2, $3) ORDER BY g.last_at DESC, g.key DESC LIMIT $4`
	}
	ctx := r.Context()
	out := dto.AdminReportGroups{Groups: []dto.AdminReportGroup{}}
	err := h.inTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sql, open, cAt, cKey, reportGroupsPage+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var g dto.AdminReportGroup
			var off, imp, oth int
			if err := rows.Scan(&g.Key, &g.Handle, &g.TargetKind, &g.AuctionID, &g.LotNumber, &g.TargetText, &g.Count,
				&off, &imp, &oth, &g.FirstAt, &g.LastAt, &g.ReportIDs); err != nil {
				return err
			}
			g.Categories = map[string]int{}
			for k, v := range map[string]int{dto.ReportOffensive: off, dto.ReportImpersonation: imp, dto.ReportOther: oth} {
				if v > 0 {
					g.Categories[k] = v
				}
			}
			out.Groups = append(out.Groups, g)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(out.Groups) > reportGroupsPage {
			out.Groups = out.Groups[:reportGroupsPage]
			last := out.Groups[reportGroupsPage-1]
			at := last.FirstAt
			if !open {
				at = last.LastAt
			}
			out.NextCursor = encodeGroupCursor(at, last.Key)
		}
		return audit.Write(ctx, tx, audit.Entry{AdminID: adminID(r), Action: audit.ReportList, TargetKind: audit.TargetReport,
			Summary: map[string]any{"status": status, "groups": len(out.Groups)}})
	})
	if err != nil {
		h.fail(w, r, "report list", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// Report is GET /admin/api/reports/{id}[?reveal=1], audited as report.view, or as
// report.reveal when the message is revealed.
func (h *Handlers) Report(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if uuid.Validate(id) != nil {
		notFound(w)
		return
	}
	reveal := r.URL.Query().Get("reveal") == "1"
	ctx := r.Context()
	var rep dto.AdminReport
	err := h.inTx(ctx, func(tx pgx.Tx) error {
		var message string
		err := tx.QueryRow(ctx, `SELECT r.id::text, COALESCE(st.handle, ''), r.target_kind, COALESCE(r.auction_id::text, ''),
				r.lot_number, COALESCE(r.target_text, ''), r.category, r.message, r.locale, r.status, COALESCE(r.resolution, ''),
				COALESCE(r.resolved_by::text, ''), r.resolved_at, r.created_at
			FROM reports r LEFT JOIN streamers st ON st.user_id = r.streamer_id WHERE r.id = $1`, id).
			Scan(&rep.ID, &rep.Handle, &rep.TargetKind, &rep.AuctionID, &rep.LotNumber, &rep.TargetText, &rep.Category,
				&message, &rep.Locale, &rep.Status, &rep.Resolution, &rep.ResolvedBy, &rep.ResolvedAt, &rep.CreatedAt)
		if db.IsNoRows(err) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		rep.HasMessage = message != ""
		action := audit.ReportView
		if reveal {
			rep.Message, action = message, audit.ReportReveal
		}
		return audit.Write(ctx, tx, audit.Entry{AdminID: adminID(r), Action: action, TargetKind: audit.TargetReport, TargetID: id})
	})
	switch {
	case errors.Is(err, errNotFound):
		notFound(w)
	case err != nil:
		h.fail(w, r, "report view", err)
	default:
		httpx.WriteJSON(w, http.StatusOK, rep)
	}
}

var (
	errReportsClosed  = errors.New("admin: a report is closed already")
	errMixedStreamers = errors.New("admin: reports of several streamers")
	errNoLot          = errors.New("admin: no such lot")
	errNoParticipant  = errors.New("admin: no such participant")
)

// ResolveReports is POST /admin/api/reports/resolve (204), audited as report.resolve.
// Every id must be an open report; hide_lot_name, hide_nickname and block_streamer need
// reports of one streamer (and hide_lot_name of one lot). block_streamer needs a fresh login.
func (h *Handlers) ResolveReports(w http.ResponseWriter, r *http.Request) {
	var req dto.ReportResolve
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteDecodeError(w, err)
		return
	}
	if len(req.IDs) == 0 || len(req.IDs) > maxResolveIDs {
		invalid(w, "ids must name 1 to 200 reports")
		return
	}
	for _, id := range req.IDs {
		if uuid.Validate(id) != nil {
			invalid(w, "ids must be report ids")
			return
		}
	}
	switch req.Action {
	case dto.ResolveDismiss, dto.ResolveHideLotName:
	case dto.ResolveHideNickname:
		if uuid.Validate(req.ParticipantID) != nil {
			invalid(w, "hide_nickname needs participantId")
			return
		}
	case dto.ResolveBlockStreamer:
		if !auth.RequireFreshAdmin(w, r, h.now()) {
			return
		}
	default:
		invalid(w, "action must be dismiss, hide_lot_name, hide_nickname or block_streamer")
		return
	}
	reason, ok := reasonOf(w, req.Reason)
	if !ok {
		return
	}
	ctx := r.Context()
	var blocked *blockResult
	var streamerID string
	err := h.inTx(ctx, func(tx pgx.Tx) error {
		type target struct {
			streamer, auction string
			lot               *int
		}
		rows, err := tx.Query(ctx, `SELECT id::text, status, COALESCE(streamer_id::text, ''), COALESCE(auction_id::text, ''), lot_number
			FROM reports WHERE id = ANY($1::uuid[]) ORDER BY id FOR UPDATE`, req.IDs)
		if err != nil {
			return err
		}
		var targets []target
		found := map[string]bool{}
		closed := false
		for rows.Next() {
			var id, status string
			var t target
			if err := rows.Scan(&id, &status, &t.streamer, &t.auction, &t.lot); err != nil {
				rows.Close()
				return err
			}
			found[id] = true
			closed = closed || status != reportStatusOpen
			targets = append(targets, t)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range req.IDs {
			if !found[strings.ToLower(id)] {
				return errNotFound
			}
		}
		if closed {
			return errReportsClosed
		}
		streamerID = targets[0].streamer
		for _, t := range targets {
			if t.streamer != streamerID {
				if req.Action != dto.ResolveDismiss {
					return errMixedStreamers
				}
				streamerID = ""
			}
		}

		status, summary := reportStatusAct, map[string]any{"action": req.Action, "streamerId": streamerID, "reportIds": req.IDs}
		switch req.Action {
		case dto.ResolveDismiss:
			status = reportStatusDism
		case dto.ResolveHideLotName:
			t := targets[0]
			for _, o := range targets {
				if o.auction != t.auction || o.lot == nil || t.lot == nil || *o.lot != *t.lot {
					return errNoLot
				}
			}
			lotID, err := h.findLot(ctx, tx, streamerID, t.auction, *t.lot)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO public_redactions (id, streamer_id, kind, auction_id, lot_id, by_admin, created_by)
				VALUES ($1, $2, 'lot', $3, $4, true, $5)
				ON CONFLICT (auction_id, lot_id) WHERE kind = 'lot' DO UPDATE SET by_admin = true`,
				uuid.Must(uuid.NewV7()).String(), streamerID, t.auction, lotID, adminID(r)); err != nil {
				return err
			}
			summary["auctionId"], summary["lotNumber"] = t.auction, *t.lot
			if err := cdn.QueueStreamer(ctx, tx, streamerID); err != nil {
				return err
			}
		case dto.ResolveHideNickname:
			var ok bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM participants WHERE id = $1 AND streamer_id = $2)`,
				req.ParticipantID, streamerID).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				return errNoParticipant
			}
			if _, err := tx.Exec(ctx, `INSERT INTO public_redactions (id, streamer_id, kind, participant_id, by_admin, created_by)
				VALUES ($1, $2, 'participant', $3, true, $4)
				ON CONFLICT (streamer_id, participant_id) WHERE kind = 'participant' DO UPDATE SET by_admin = true`,
				uuid.Must(uuid.NewV7()).String(), streamerID, req.ParticipantID, adminID(r)); err != nil {
				return err
			}
			summary["participantId"] = req.ParticipantID
			if err := cdn.QueueStreamer(ctx, tx, streamerID); err != nil {
				return err
			}
		case dto.ResolveBlockStreamer:
			res, err := blockTx(ctx, tx, streamerID, reason, adminID(r))
			if err != nil && !errors.Is(err, errAlreadyBlocked) {
				return err
			}
			if err == nil {
				blocked = &res
			}
			summary["blocked"] = err == nil
		}
		if _, err := tx.Exec(ctx, `UPDATE reports SET status = $2, resolution = $3, resolved_by = $4, resolved_at = now()
			WHERE id = ANY($1::uuid[])`, req.IDs, status, req.Action, adminID(r)); err != nil {
			return err
		}
		return audit.Write(ctx, tx, audit.Entry{AdminID: adminID(r), Action: audit.ReportResolve, TargetKind: audit.TargetReport,
			TargetID: audit.JoinTargetIDs(req.IDs), Reason: reason, Summary: summary})
	})
	switch {
	case errors.Is(err, errNotFound):
		notFound(w)
		return
	case errors.Is(err, errReportsClosed):
		httpx.WriteError(w, http.StatusConflict, dto.CodeConflict, "a report was resolved already")
		return
	case errors.Is(err, errMixedStreamers):
		invalid(w, "this action needs reports about one streamer")
		return
	case errors.Is(err, errNoLot):
		invalid(w, "hide_lot_name needs reports about one existing lot")
		return
	case errors.Is(err, errNoParticipant):
		invalid(w, "participantId is not a participant of this streamer")
		return
	case errors.Is(err, errSelf):
		h.blockError(w, r, "resolve", err)
		return
	case err != nil:
		h.fail(w, r, "resolve reports", err)
		return
	}
	if blocked != nil {
		h.afterBlock(context.WithoutCancel(ctx), streamerID, *blocked)
	}
	w.WriteHeader(http.StatusNoContent)
}

// findLot finds a lot's id by its number in an auction of the streamer (a report's auction
// id is whatever the reporter sent): in the read model of an ended auction, else in the
// latest snapshot, else in the running auction (snapshots are written every 200 events, so a
// new lot is usually only there).
func (h *Handlers) findLot(ctx context.Context, tx pgx.Tx, streamerID, auctionID string, number int) (string, error) {
	var lotID string
	var mine bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM auctions WHERE id = $1 AND streamer_id = $2)`,
		auctionID, streamerID).Scan(&mine); err != nil {
		return "", err
	}
	if !mine {
		return "", errNoLot
	}
	err := tx.QueryRow(ctx, `SELECT lot_id::text FROM history_lots WHERE auction_id = $1 AND number = $2`, auctionID, number).Scan(&lotID)
	if err == nil {
		return lotID, nil
	}
	if !db.IsNoRows(err) {
		return "", err
	}
	err = tx.QueryRow(ctx, `SELECT l->>'id' FROM auction_snapshots s, jsonb_array_elements(s.state->'lots') l
		WHERE s.auction_id = $1 AND (l->>'number')::int = $2 ORDER BY s.seq DESC LIMIT 1`, auctionID, number).Scan(&lotID)
	if err == nil && uuid.Validate(lotID) == nil {
		return lotID, nil
	}
	if err != nil && !db.IsNoRows(err) {
		return "", err
	}
	if h.live == nil {
		return "", errNoLot
	}
	st, err := h.live.AdminState(ctx, streamerID, auctionID)
	if err != nil {
		return "", err
	}
	for _, l := range st.Lots {
		if l.Number == number {
			return l.ID, nil
		}
	}
	return "", errNoLot
}
