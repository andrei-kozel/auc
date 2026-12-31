package admin

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"auc/backend/internal/admin/audit"
	"auc/backend/internal/auth"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/privacy"
)

// Jobs inserts River jobs in the caller's transaction (river.Client.InsertTx).
type Jobs interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// LiveState reads a streamer's live auction as the streamer (engine.Current,
// engine.AdminState), also of a blocked one: for the access export (m5-design §8.3) and for
// hiding a lot's name.
type LiveState interface {
	Current(ctx context.Context, userID string) (*dto.AuctionSummary, error)
	AdminState(ctx context.Context, streamerID, auctionID string) (dto.AuctionState, error)
}

const (
	privacyPage     = 50
	maxCandidates   = 200
	maxNicknameLen  = 64
	privacyOpen     = "open"
	privacyRunning  = "running"
	privacyDone     = "done"
	privacyRejected = "rejected"
	privacyFailed   = "failed"
	kindErasure     = "erasure"
	kindAccess      = "access"
)

var (
	errWrongKind         = errors.New("admin: wrong request kind")
	errWrongStatus       = errors.New("admin: wrong request status")
	errUnknownIDs        = errors.New("admin: unknown participant ids")
	errOutOfScope        = errors.New("admin: participants outside the request")
	errScopeMismatch     = errors.New("admin: participant ids do not match the completed request scope")
	errProjectionPending = errors.New("admin: ended auction history projection is still pending")
)

// --- participants ---------------------------------------------------------------------

// candidateSQL finds participants by a verified Twitch id (every streamer: the Twitch
// identity and the user's own manual identity) and by handles × nicknames (exact,
// case-insensitive), with match provenance and bid counts from the history read model.
const candidateSQL = `
	WITH found AS (
		SELECT id, true AS identity_match FROM participants WHERE $1 <> '' AND source = 'twitch' AND source_user_key = $1
		UNION ALL
		SELECT p.id, true AS identity_match FROM participants p JOIN user_logins l ON l.provider = 'twitch' AND l.provider_user_id = $1
		 WHERE $1 <> '' AND p.source_user_key = 'user:' || l.user_id::text
		UNION ALL
		SELECT p.id, false AS identity_match FROM participants p JOIN streamers s ON s.user_id = p.streamer_id
		 WHERE s.handle = ANY($2::text[]) AND lower(p.nickname) = ANY($3::text[])
	), matched AS (
		SELECT id, bool_or(identity_match) AS identity_match FROM found GROUP BY id
	)
	SELECT p.id::text, s.handle, p.source, p.nickname, p.erased_at IS NOT NULL, m.identity_match,
	       count(DISTINCT hb.text_key)::int, min(hb.created_at), max(hb.created_at)
	  FROM matched m
	  JOIN participants p ON p.id = m.id
	  JOIN streamers s ON s.user_id = p.streamer_id
	  LEFT JOIN history_bids hb ON hb.streamer_id = p.streamer_id AND hb.participant_id = p.id
	 GROUP BY p.id, s.handle, m.identity_match
	 ORDER BY m.identity_match DESC, s.handle, p.source, lower(p.nickname), p.id
	 LIMIT ` + "201"

// outOfScopeSQL counts the chosen participants ($2) that request $1 does not cover (PD5-17), for
// an erasure as for an export: a
// verified Twitch login covers its own identities (as in candidateSQL) at every streamer,
// anything else only the streamers named in the request.
const outOfScopeSQL = `
	SELECT count(*) FROM privacy_requests r, participants p JOIN streamers s ON s.user_id = p.streamer_id
	 WHERE r.id = $1 AND p.id = ANY($2::uuid[])
	   AND NOT EXISTS (SELECT 1 FROM unnest(r.handles) h WHERE lower(h) = s.handle)
	   AND NOT (p.source = 'twitch' AND p.source_user_key = COALESCE(r.twitch_user_id, ''))
	   AND NOT EXISTS (SELECT 1 FROM user_logins l WHERE l.provider = 'twitch' AND l.provider_user_id = r.twitch_user_id
	                      AND p.source_user_key = 'user:' || l.user_id::text)`

// checkScope answers errOutOfScope unless the request covers every chosen participant.
func checkScope(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, requestID string, ids []string) error {
	var outside int
	if err := q.QueryRow(ctx, outOfScopeSQL, requestID, ids).Scan(&outside); err != nil {
		return err
	}
	if outside > 0 {
		return errOutOfScope
	}
	return nil
}

// candidates runs candidateSQL; more than maxCandidates is a 400 for the caller to narrow.
func candidates(ctx context.Context, tx pgx.Tx, twitchID string, handles, nicknames []string) ([]dto.AdminParticipant, error) {
	lh := make([]string, 0, len(handles))
	for _, h := range handles {
		lh = append(lh, auth.NormalizeHandle(h))
	}
	ln := make([]string, 0, len(nicknames))
	for _, n := range nicknames {
		ln = append(ln, strings.ToLower(strings.TrimSpace(n)))
	}
	rows, err := tx.Query(ctx, candidateSQL, twitchID, lh, ln)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (dto.AdminParticipant, error) {
		var p dto.AdminParticipant
		err := row.Scan(&p.ParticipantID, &p.Handle, &p.Source, &p.Nickname, &p.Erased, &p.IdentityMatch, &p.Bids, &p.FirstAt, &p.LastAt)
		return p, err
	})
}

func participantIDSlice(ps []dto.AdminParticipant) []string {
	ids := make([]string, len(ps))
	for i, p := range ps {
		ids[i] = p.ParticipantID
	}
	return ids
}

func participantIDs(ps []dto.AdminParticipant) string {
	return strings.Join(participantIDSlice(ps), ",")
}

// Participants is GET /admin/api/participants?handle=&nickname= or ?twitchId=, audited as
// participant.search (target = the matched ids; the nickname is not logged).
func (h *Handlers) Participants(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	twitchID := strings.TrimSpace(q.Get("twitchId"))
	handle, nickname := strings.TrimSpace(q.Get("handle")), strings.TrimSpace(q.Get("nickname"))
	var by string
	switch {
	case twitchID != "" && handle == "" && nickname == "":
		if len(twitchID) > 64 || !utf8.ValidString(twitchID) {
			invalid(w, "twitchId is too long")
			return
		}
		by = "twitchId"
	case twitchID == "" && handle != "" && nickname != "":
		if len(handle) > 64 || !utf8.ValidString(nickname) || utf8.RuneCountInString(nickname) > maxNicknameLen {
			invalid(w, "handle or nickname is too long")
			return
		}
		by = "nickname"
	default:
		invalid(w, "give handle and nickname, or twitchId")
		return
	}
	ctx := r.Context()
	var items []dto.AdminParticipant
	err := h.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		if by == "twitchId" {
			items, err = candidates(ctx, tx, twitchID, nil, nil)
		} else {
			items, err = candidates(ctx, tx, "", []string{handle}, []string{nickname})
		}
		if err != nil {
			return err
		}
		items = items[:min(len(items), maxCandidates)]
		ids := participantIDSlice(items)
		return audit.Write(ctx, tx, audit.Entry{AdminID: adminID(r), Action: audit.ParticipantSearch,
			TargetKind: audit.TargetParticipant, TargetID: audit.JoinTargetIDs(ids),
			Summary: map[string]any{"by": by, "results": len(items), "participantIds": ids}})
	})
	if err != nil {
		h.fail(w, r, "participant search", err)
		return
	}
	if items == nil {
		items = []dto.AdminParticipant{}
	}
	httpx.WriteJSON(w, http.StatusOK, dto.AdminParticipants{Items: items})
}

// --- privacy requests -----------------------------------------------------------------

const privacySQL = `SELECT id::text, kind, status, COALESCE(handles, '{}'), COALESCE(nicknames, '{}'),
	COALESCE(details, ''), COALESCE(twitch_user_id, ''), COALESCE(requester_user_id::text, ''),
	COALESCE(scope::text[], '{}'), COALESCE(decided_by::text, ''), COALESCE(decision_reason, ''),
	created_at, closed_at, redacted_at FROM privacy_requests`

func scanPrivacy(row pgx.Row) (dto.AdminPrivacyRequest, error) {
	var p dto.AdminPrivacyRequest
	err := row.Scan(&p.ID, &p.Kind, &p.Status, &p.Handles, &p.Nicknames, &p.Details, &p.TwitchUserID,
		&p.RequesterUserID, &p.Scope, &p.DecidedBy, &p.DecisionReason, &p.CreatedAt, &p.ClosedAt, &p.RedactedAt)
	if len(p.Scope) == 0 {
		p.Scope = nil
	}
	return p, err
}

// privacy cursor: "unix-nanos|id", base64url.
func encodePrivacyCursor(at time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(at.UnixNano(), 10) + "|" + id))
}

func decodePrivacyCursor(s string) (time.Time, string, bool) {
	if len(s) > 128 {
		return time.Time{}, "", false
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return time.Time{}, "", false
	}
	ns, id, ok := strings.Cut(string(b), "|")
	n, err := strconv.ParseInt(ns, 10, 64)
	if !ok || err != nil || uuid.Validate(id) != nil {
		return time.Time{}, "", false
	}
	return time.Unix(0, n), id, true
}

// PrivacyRequests is GET /admin/api/privacy-requests?status=&cursor=: without a status the
// working queue (open, running, failed), oldest first; open, running and failed alone also
// oldest first; done and rejected newest closed first. 50 per page. Audited as privacy.view
// (target = the listed ids).
func (h *Handlers) PrivacyRequests(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	status := q.Get("status")
	var statuses []string
	closed := false
	switch status {
	case "":
		statuses = []string{privacyOpen, privacyRunning, privacyFailed}
	case privacyOpen, privacyRunning, privacyFailed:
		statuses = []string{status}
	case privacyDone, privacyRejected:
		statuses, closed = []string{status}, true
	default:
		invalid(w, "unknown status")
		return
	}
	var curAt *time.Time
	var curID *string
	if c := q.Get("cursor"); c != "" {
		at, id, ok := decodePrivacyCursor(c)
		if !ok {
			invalid(w, "bad cursor")
			return
		}
		curAt, curID = &at, &id
	}
	sql := privacySQL + ` WHERE status = ANY($1::text[])
		AND ($2::timestamptz IS NULL OR (created_at, id) > ($2, $3::uuid))
		ORDER BY created_at, id LIMIT ` + strconv.Itoa(privacyPage+1)
	if closed {
		sql = privacySQL + ` WHERE status = ANY($1::text[])
			AND ($2::timestamptz IS NULL OR (closed_at, id) < ($2, $3::uuid))
			ORDER BY closed_at DESC, id DESC LIMIT ` + strconv.Itoa(privacyPage+1)
	}
	ctx := r.Context()
	var out dto.AdminPrivacyRequests
	err := h.inTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sql, statuses, curAt, curID)
		if err != nil {
			return err
		}
		items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (dto.AdminPrivacyRequest, error) { return scanPrivacy(row) })
		if err != nil {
			return err
		}
		if len(items) > privacyPage {
			items = items[:privacyPage]
			last := items[len(items)-1]
			at := last.CreatedAt
			if closed && last.ClosedAt != nil {
				at = *last.ClosedAt
			}
			out.NextCursor = encodePrivacyCursor(at, last.ID)
		}
		out.Items = items
		ids := make([]string, len(items))
		for i, p := range items {
			ids[i] = p.ID
		}
		return audit.Write(ctx, tx, audit.Entry{AdminID: adminID(r), Action: audit.PrivacyView,
			TargetKind: audit.TargetPrivacyRequest, TargetID: audit.JoinTargetIDs(ids),
			Summary: map[string]any{"status": status, "results": len(items), "requestIds": ids}})
	})
	if err != nil {
		h.fail(w, r, "privacy list", err)
		return
	}
	if out.Items == nil {
		out.Items = []dto.AdminPrivacyRequest{}
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// PrivacyRequest is GET /admin/api/privacy-requests/{id}: the request with suggested
// candidates (the verified Twitch id everywhere; handles × nicknames), audited as
// privacy.view.
func (h *Handlers) PrivacyRequest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if uuid.Validate(id) != nil {
		notFound(w)
		return
	}
	ctx := r.Context()
	var p dto.AdminPrivacyRequest
	err := h.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		p, err = scanPrivacy(tx.QueryRow(ctx, privacySQL+` WHERE id = $1`, id))
		if db.IsNoRows(err) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if p.RedactedAt == nil {
			c, err := candidates(ctx, tx, p.TwitchUserID, p.Handles, p.Nicknames)
			if err != nil {
				return err
			}
			p.Candidates = c[:min(len(c), maxCandidates)]
		}
		return audit.Write(ctx, tx, audit.Entry{AdminID: adminID(r), Action: audit.PrivacyView,
			TargetKind: audit.TargetPrivacyRequest, TargetID: id, Summary: map[string]int{"candidates": len(p.Candidates)}})
	})
	switch {
	case errors.Is(err, errNotFound):
		notFound(w)
	case err != nil:
		h.fail(w, r, "privacy view", err)
	default:
		httpx.WriteJSON(w, http.StatusOK, p)
	}
}

// participantList validates 1 to 200 participant ids (deduplicated, lower case).
func participantList(ids []string) ([]string, bool) {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.ToLower(strings.TrimSpace(id))
		if uuid.Validate(id) != nil {
			return nil, false
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out, len(out) >= 1 && len(out) <= maxCandidates
}

// lockRequest loads a request's kind and status FOR UPDATE and checks them.
func lockRequest(ctx context.Context, tx pgx.Tx, id, kind string, statuses ...string) (string, error) {
	var k, status string
	err := tx.QueryRow(ctx, `SELECT kind, status FROM privacy_requests WHERE id = $1 FOR UPDATE`, id).Scan(&k, &status)
	switch {
	case db.IsNoRows(err):
		return "", errNotFound
	case err != nil:
		return "", err
	case kind != "" && k != kind:
		return status, errWrongKind
	case !slices.Contains(statuses, status):
		return status, errWrongStatus
	}
	return status, nil
}

func (h *Handlers) privacyError(w http.ResponseWriter, r *http.Request, what string, err error) {
	switch {
	case errors.Is(err, errNotFound):
		notFound(w)
	case errors.Is(err, errWrongKind):
		httpx.WriteError(w, http.StatusConflict, dto.CodeConflict, "the request is of the other kind")
	case errors.Is(err, errWrongStatus):
		httpx.WriteError(w, http.StatusConflict, dto.CodeConflict, "the request is not in a state that allows this")
	case errors.Is(err, errUnknownIDs):
		invalid(w, "unknown participant id")
	case errors.Is(err, errOutOfScope):
		invalid(w, "without a matching Twitch login only participants of the streamers named in the request can be chosen")
	case errors.Is(err, errScopeMismatch):
		httpx.WriteError(w, http.StatusConflict, dto.CodeConflict, "completed request scope cannot be changed")
	case errors.Is(err, errProjectionPending):
		w.Header().Set("Retry-After", "5")
		httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "ended auction history is still being indexed; retry shortly")
	default:
		h.fail(w, r, what, err)
	}
}

// ExecutePrivacy is POST /admin/api/privacy-requests/{id}/execute (re-login; 202): an open or
// failed erasure request becomes running with the chosen scope, and the privacy.erase job
// is queued in the same transaction. Audited as privacy.execute.
func (h *Handlers) ExecutePrivacy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if uuid.Validate(id) != nil {
		notFound(w)
		return
	}
	if !auth.RequireFreshAdmin(w, r, h.now()) {
		return
	}
	var req dto.PrivacyExecute
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteDecodeError(w, err)
		return
	}
	ids, ok := participantList(req.ParticipantIDs)
	if !ok {
		invalid(w, "1 to 200 participant ids are required")
		return
	}
	reason, ok := reasonOf(w, req.Reason)
	if !ok {
		return
	}
	if h.jobs == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "the job queue is not configured")
		return
	}
	ctx := r.Context()
	err := h.inTx(ctx, func(tx pgx.Tx) error {
		before, err := lockRequest(ctx, tx, id, kindErasure, privacyOpen, privacyFailed)
		if err != nil {
			return err
		}
		var n, streamers int
		if err := tx.QueryRow(ctx, `SELECT count(*), count(DISTINCT streamer_id) FROM participants WHERE id = ANY($1::uuid[])`,
			ids).Scan(&n, &streamers); err != nil {
			return err
		}
		if n != len(ids) {
			return errUnknownIDs
		}
		if err := checkScope(ctx, tx, id, ids); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE privacy_requests SET status = 'running', scope = $2::uuid[], decided_by = $3,
			decision_reason = $4, closed_at = NULL WHERE id = $1`, id, ids, adminID(r), reason); err != nil {
			return err
		}
		if _, err := h.jobs.InsertTx(ctx, tx, privacy.EraseArgs{RequestID: id}, nil); err != nil {
			return err
		}
		return audit.Write(ctx, tx, audit.Entry{AdminID: adminID(r), Action: audit.PrivacyExecute,
			TargetKind: audit.TargetPrivacyRequest, TargetID: id, Reason: reason,
			Summary: map[string]any{"before": before, "participants": n, "streamers": streamers}})
	})
	if err != nil {
		h.privacyError(w, r, "privacy execute", err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// RejectPrivacy is POST /admin/api/privacy-requests/{id}/reject (204): an open or failed
// request is closed as rejected. Audited as privacy.reject.
func (h *Handlers) RejectPrivacy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if uuid.Validate(id) != nil {
		notFound(w)
		return
	}
	var req dto.AdminReason
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteDecodeError(w, err)
		return
	}
	reason, ok := reasonOf(w, req.Reason)
	if !ok {
		return
	}
	ctx := r.Context()
	err := h.inTx(ctx, func(tx pgx.Tx) error {
		before, err := lockRequest(ctx, tx, id, "", privacyOpen, privacyFailed)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE privacy_requests SET status = 'rejected', closed_at = now(), decided_by = $2,
			decision_reason = $3 WHERE id = $1`, id, adminID(r), reason); err != nil {
			return err
		}
		return audit.Write(ctx, tx, audit.Entry{AdminID: adminID(r), Action: audit.PrivacyReject,
			TargetKind: audit.TargetPrivacyRequest, TargetID: id, Reason: reason, Summary: map[string]string{"before": before}})
	})
	if err != nil {
		h.privacyError(w, r, "privacy reject", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// exportParticipant is a participant of an access export with its streamer.
type exportParticipant struct {
	dto.AccessExportParticipant
	id, streamerID string
	live           []dto.AccessExportBid // bids in the live auction, after the ended ones
	liveIDs        []string              // bid ids for deduplicating against history_bids
	liveKeys       []string              // their bid_texts keys
}

func sameScope(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	sa, sb := slices.Clone(a), slices.Clone(b)
	slices.Sort(sa)
	slices.Sort(sb)
	return slices.Equal(sa, sb)
}

// ExportPrivacy is GET /admin/api/privacy-requests/{id}/export?participantIds=a,b (re-login;
// access requests): the requester's bids at the chosen participants (m5-design §8.3), from
// history_bids for ended auctions and the engine for the live one, messages from
// bid_texts. The first export closes the request as done and locks its scope; later
// downloads enforce the recorded scope. Audited as privacy.export.
func (h *Handlers) ExportPrivacy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if uuid.Validate(id) != nil {
		notFound(w)
		return
	}
	if !auth.RequireFreshAdmin(w, r, h.now()) {
		return
	}
	raw := strings.TrimSpace(r.URL.Query().Get("participantIds"))
	if len(raw) > maxCandidates*40 {
		invalid(w, "1 to 200 participant ids are required")
		return
	}
	var ids []string
	if raw != "" {
		var ok bool
		ids, ok = participantList(strings.Split(raw, ","))
		if !ok {
			invalid(w, "1 to 200 participant ids are required")
			return
		}
	}
	ctx := r.Context()

	// The request, participants and live auctions first: engine reads stay outside the transaction.
	var status, kind string
	var savedScope []string
	err := h.pool.QueryRow(ctx, `SELECT kind, status, COALESCE(scope::text[], '{}') FROM privacy_requests WHERE id = $1`, id).
		Scan(&kind, &status, &savedScope)
	switch {
	case db.IsNoRows(err):
		notFound(w)
		return
	case err != nil:
		h.fail(w, r, "privacy export", err)
		return
	case kind != kindAccess:
		h.privacyError(w, r, "privacy export", errWrongKind)
		return
	case status != privacyOpen && status != privacyDone:
		h.privacyError(w, r, "privacy export", errWrongStatus)
		return
	}
	if status == privacyDone && len(savedScope) > 0 {
		if len(ids) == 0 {
			ids = savedScope
		} else if !sameScope(ids, savedScope) {
			h.privacyError(w, r, "privacy export", errScopeMismatch)
			return
		}
	} else if len(ids) == 0 {
		invalid(w, "1 to 200 participant ids are required")
		return
	}

	rows, err := h.pool.Query(ctx, `SELECT p.id::text, p.streamer_id::text, s.handle, p.source, p.nickname
		FROM participants p JOIN streamers s ON s.user_id = p.streamer_id
		WHERE p.id = ANY($1::uuid[]) ORDER BY s.handle, p.source, p.id`, ids)
	if err != nil {
		h.fail(w, r, "privacy export", err)
		return
	}
	ps, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*exportParticipant, error) {
		p := &exportParticipant{}
		err := row.Scan(&p.id, &p.streamerID, &p.Handle, &p.Source, &p.Nickname)
		p.Bids = []dto.AccessExportBid{}
		return p, err
	})
	if err != nil {
		h.fail(w, r, "privacy export", err)
		return
	}
	if len(ps) != len(ids) {
		h.privacyError(w, r, "privacy export", errUnknownIDs)
		return
	}
	if err := checkScope(ctx, h.pool, id, ids); err != nil {
		h.privacyError(w, r, "privacy export", err)
		return
	}
	byID := map[string]*exportParticipant{}
	streamerSet := map[string]struct{}{}
	streamerIDs := make([]string, 0, len(ps))
	for _, p := range ps {
		byID[p.id] = p
		if _, ok := streamerSet[p.streamerID]; !ok {
			streamerSet[p.streamerID] = struct{}{}
			streamerIDs = append(streamerIDs, p.streamerID)
		}
	}
	if err := h.liveBids(ctx, ps, byID); err != nil {
		h.fail(w, r, "privacy export live", err)
		return
	}

	n := 0
	err = h.inTx(ctx, func(tx pgx.Tx) error {
		before, err := lockRequest(ctx, tx, id, kindAccess, privacyOpen, privacyDone)
		if err != nil {
			return err
		}
		if before == privacyDone {
			var lockedScope []string
			if err := tx.QueryRow(ctx, `SELECT COALESCE(scope::text[], '{}') FROM privacy_requests WHERE id = $1`, id).Scan(&lockedScope); err != nil {
				return err
			}
			if len(lockedScope) > 0 && !sameScope(ids, lockedScope) {
				return errScopeMismatch
			}
		}
		// Do not complete an export while an ended auction of any in-scope streamer has not yet
		// been projected to history_bids (an auction could end right before liveBids ran).
		var unprojected bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM auctions WHERE streamer_id = ANY($1::uuid[]) AND status = 'ended' AND history_version IS NULL
		)`, streamerIDs).Scan(&unprojected); err != nil {
			return err
		}
		if unprojected {
			return errProjectionPending
		}
		// Reset per-attempt slices in case inTx retries.
		for _, p := range ps {
			p.Bids = p.Bids[:0]
		}
		endedBidIDs := map[string]struct{}{}
		rows, err := tx.Query(ctx, `SELECT hb.bid_id::text, hb.participant_id::text, hb.auction_id::text, a.name, hb.ended_at,
				COALESCE(hl.name, ''), hb.amount, hb.created_at, t.message
			FROM history_bids hb
			JOIN auctions a ON a.id = hb.auction_id
			LEFT JOIN history_lots hl ON hl.auction_id = hb.auction_id AND hl.lot_id = hb.lot_id
			LEFT JOIN bid_texts t ON t.bid_id = hb.text_key
			WHERE hb.participant_id = ANY($1::uuid[])
			ORDER BY hb.created_at, hb.bid_id`, ids)
		if err != nil {
			return err
		}
		var bidID, pid string
		var b dto.AccessExportBid
		var ended time.Time
		_, err = pgx.ForEachRow(rows, []any{&bidID, &pid, &b.AuctionID, &b.AuctionName, &ended, &b.LotName, &b.Amount, &b.CreatedAt, &b.Message},
			func() error {
				e := ended
				b.EndedAt = &e
				endedBidIDs[bidID] = struct{}{}
				byID[pid].Bids = append(byID[pid].Bids, b)
				b = dto.AccessExportBid{}
				return nil
			})
		if err != nil {
			return err
		}
		if err := liveTexts(ctx, tx, ps); err != nil {
			return err
		}
		// Reconcile live bids against history_bids by bid ID (preferring the ended record if
		// an auction finished and projected between liveBids and this transaction).
		n = 0
		for _, p := range ps {
			seenLive := map[string]struct{}{}
			for i, lb := range p.live {
				lid := p.liveIDs[i]
				if _, inEnded := endedBidIDs[lid]; inEnded {
					continue
				}
				if _, dup := seenLive[lid]; dup {
					continue
				}
				seenLive[lid] = struct{}{}
				p.Bids = append(p.Bids, lb)
			}
			n += len(p.Bids)
		}
		if before == privacyOpen {
			if _, err := tx.Exec(ctx, `UPDATE privacy_requests SET status = 'done', closed_at = now(), scope = $2::uuid[],
				decided_by = $3 WHERE id = $1`, id, ids, adminID(r)); err != nil {
				return err
			}
		}
		return audit.Write(ctx, tx, audit.Entry{AdminID: adminID(r), Action: audit.PrivacyExport,
			TargetKind: audit.TargetPrivacyRequest, TargetID: id,
			Summary: map[string]any{"before": before, "participants": len(ps), "participantIds": ids, "bids": n}})
	})
	if err != nil {
		h.privacyError(w, r, "privacy export", err)
		return
	}
	out := dto.AccessExport{GeneratedAt: h.now().UTC(), Participants: make([]dto.AccessExportParticipant, len(ps))}
	for i, p := range ps {
		out.Participants[i] = p.AccessExportParticipant
	}
	w.Header().Set("Content-Disposition", `attachment; filename="privacy-export-`+id+`.json"`)
	httpx.WriteJSON(w, http.StatusOK, out)
}

// liveBids collects the bids of the participants in their streamers' live auctions (read
// as the streamer) with each bid's text key for liveTexts.
func (h *Handlers) liveBids(ctx context.Context, ps []*exportParticipant, byID map[string]*exportParticipant) error {
	if h.live == nil {
		return nil
	}
	seen := map[string]bool{}
	for _, p := range ps {
		if seen[p.streamerID] {
			continue
		}
		seen[p.streamerID] = true
		sum, err := h.live.Current(ctx, p.streamerID)
		if err != nil {
			return err
		}
		if sum == nil {
			continue
		}
		st, err := h.live.AdminState(ctx, p.streamerID, sum.ID)
		if err != nil {
			return err
		}
		add := func(lotName string, b dto.Bid) {
			ep := byID[b.ParticipantID]
			if ep == nil || ep.streamerID != p.streamerID {
				return
			}
			var amount int64
			if b.Amount != nil {
				amount = *b.Amount
			}
			ep.live = append(ep.live, dto.AccessExportBid{AuctionID: sum.ID, AuctionName: sum.Name, LotName: lotName,
				Amount: amount, CreatedAt: b.CreatedAt})
			ep.liveIDs = append(ep.liveIDs, b.ID)
			key := b.ID
			if b.SplitGroupID != "" {
				key = b.SplitGroupID
			}
			ep.liveKeys = append(ep.liveKeys, key)
		}
		for _, l := range st.Lots {
			for _, b := range l.Bids {
				add(l.Name, b)
			}
		}
		for _, b := range st.Pending {
			add("", b)
		}
	}
	return nil
}

// liveTexts fills the messages of the live bids from bid_texts.
func liveTexts(ctx context.Context, tx pgx.Tx, ps []*exportParticipant) error {
	var list []string
	for _, p := range ps {
		list = append(list, p.liveKeys...)
	}
	if len(list) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT bid_id::text, message FROM bid_texts WHERE bid_id = ANY($1::uuid[])`, list)
	if err != nil {
		return err
	}
	texts := map[string]string{}
	var k, m string
	if _, err := pgx.ForEachRow(rows, []any{&k, &m}, func() error { texts[k] = m; return nil }); err != nil {
		return err
	}
	for _, p := range ps {
		for i, k := range p.liveKeys {
			if m, ok := texts[k]; ok {
				p.live[i].Message = &m
			}
		}
	}
	return nil
}
