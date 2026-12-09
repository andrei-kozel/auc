package admin

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"auc/backend/internal/admin/audit"
	"auc/backend/internal/auth"
	"auc/backend/internal/billing/plan"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
)

const maxUserResults = 20

var handlePrefix = regexp.MustCompile(`^[a-z0-9_]{3,25}$`)

// userRowSQL selects an AdminUserRow (without the plan) from users u ⟕ streamers st.
const userRowSQL = `SELECT u.id::text, COALESCE(st.handle, ''),
	COALESCE((SELECT display_name FROM user_logins l WHERE l.user_id = u.id ORDER BY last_login_at DESC LIMIT 1), ''),
	COALESCE((SELECT provider_user_id FROM user_logins l WHERE l.user_id = u.id AND l.provider = 'twitch' ORDER BY last_login_at DESC LIMIT 1), ''),
	u.role, u.created_at, u.blocked_at, COALESCE(u.blocked_reason, '')
	FROM users u LEFT JOIN streamers st ON st.user_id = u.id`

func scanUserRow(row pgx.Row) (dto.AdminUserRow, string, error) {
	var u dto.AdminUserRow
	var reason string
	err := row.Scan(&u.ID, &u.Handle, &u.DisplayName, &u.TwitchID, &u.Role, &u.CreatedAt, &u.BlockedAt, &reason)
	return u, reason, err
}

// Users is GET /admin/api/users?q=: a user uuid, a handle (exact, or prefix of ≥ 3), a
// Twitch login name or Twitch user id. Audited as user.search with the matched ids.
func (h *Handlers) Users(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" || utf8.RuneCountInString(q) > 100 || !utf8.ValidString(q) {
		invalid(w, "q must be 1 to 100 characters")
		return
	}
	var byID *string
	if uuid.Validate(q) == nil {
		id := strings.ToLower(q)
		byID = &id
	}
	handle := auth.NormalizeHandle(q)
	var like *string
	if handlePrefix.MatchString(handle) {
		l := strings.ReplaceAll(handle, "_", `\_`) + "%"
		like = &l
	}
	ctx := r.Context()
	var items []dto.AdminUserRow
	err := h.inTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, userRowSQL+`
			WHERE u.id IN (
				SELECT id FROM users WHERE id = $1::uuid
				UNION SELECT user_id FROM streamers WHERE handle = $2 OR handle LIKE $3
				UNION SELECT user_id FROM user_logins WHERE provider_user_id = $4 OR lower(display_name) = lower($4))
			ORDER BY (st.handle = $2) DESC NULLS LAST, st.handle NULLS LAST, u.created_at, u.id
			LIMIT `+strconv.Itoa(maxUserResults), byID, handle, like, q)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			u, _, err := scanUserRow(rows)
			if err != nil {
				return err
			}
			items = append(items, u)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		ids := make([]string, len(items))
		for i, u := range items {
			ids[i] = u.ID
		}
		return audit.Write(ctx, tx, audit.Entry{AdminID: adminID(r), Action: audit.UserSearch, TargetKind: audit.TargetUser,
			TargetID: audit.JoinTargetIDs(ids), Summary: map[string]any{"results": len(items), "userIds": ids}})
	})
	if err != nil {
		h.fail(w, r, "user search", err)
		return
	}
	ids := make([]string, len(items))
	for i, u := range items {
		ids[i] = u.ID
	}
	plans, err := h.plans.ForMany(ctx, ids)
	if err != nil {
		h.fail(w, r, "user search plans", err)
		return
	}
	for i := range items {
		items[i].Plan = planDTO(plans[items[i].ID])
	}
	if items == nil {
		items = []dto.AdminUserRow{}
	}
	httpx.WriteJSON(w, http.StatusOK, dto.AdminUserList{Items: items})
}

// User is GET /admin/api/users/{id}, audited as user.view.
func (h *Handlers) User(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if uuid.Validate(id) != nil {
		notFound(w)
		return
	}
	ctx := r.Context()
	now := h.now()
	var out dto.AdminUser
	err := h.inTx(ctx, func(tx pgx.Tx) error {
		row, reason, err := scanUserRow(tx.QueryRow(ctx, userRowSQL+` WHERE u.id = $1`, id))
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errNotFound
			}
			return err
		}
		out = dto.AdminUser{AdminUserRow: row, BlockedReason: reason, Logins: []dto.AdminLogin{},
			ModeratorOf: []dto.AdminUserRef{}, Moderators: []dto.AdminUserRef{}, Integrations: []dto.AdminIntegration{},
			Overrides: []dto.PlanOverride{}}

		rows, err := tx.Query(ctx, `SELECT provider, provider_user_id, display_name, linked_at, last_login_at
			FROM user_logins WHERE user_id = $1 ORDER BY linked_at`, id)
		if err != nil {
			return err
		}
		for rows.Next() {
			var l dto.AdminLogin
			if err := rows.Scan(&l.Provider, &l.ProviderUserID, &l.DisplayName, &l.LinkedAt, &l.LastLoginAt); err != nil {
				rows.Close()
				return err
			}
			out.Logins = append(out.Logins, l)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE kind = 'app'), count(*) FILTER (WHERE kind = 'admin')
			FROM sessions WHERE user_id = $1 AND expires_at > $2`, id, now).Scan(&out.Sessions.App, &out.Sessions.Admin); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT id::text FROM auctions WHERE streamer_id = $1 AND status = 'live' LIMIT 1), ''),
			(SELECT count(*) FROM auctions WHERE streamer_id = $1 AND status = 'ended'),
			(SELECT count(*) FILTER (WHERE status = 'open') FROM reports WHERE streamer_id = $1),
			(SELECT count(*) FROM reports WHERE streamer_id = $1)`, id).
			Scan(&out.LiveAuctionID, &out.EndedAuctions, &out.Reports.Open, &out.Reports.Total); err != nil {
			return err
		}

		refs := func(sql string) ([]dto.AdminUserRef, error) {
			rows, err := tx.Query(ctx, sql, id)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			out := []dto.AdminUserRef{}
			for rows.Next() {
				var ref dto.AdminUserRef
				if err := rows.Scan(&ref.ID, &ref.Handle, &ref.DisplayName); err != nil {
					return nil, err
				}
				out = append(out, ref)
			}
			return out, rows.Err()
		}
		const refSQL = `SELECT u.id::text, COALESCE(st.handle, ''),
			COALESCE((SELECT display_name FROM user_logins l WHERE l.user_id = u.id ORDER BY last_login_at DESC LIMIT 1), '')
			FROM moderator_grants g JOIN users u ON u.id = `
		if out.ModeratorOf, err = refs(refSQL + `g.streamer_id LEFT JOIN streamers st ON st.user_id = u.id
			WHERE g.user_id = $1 AND g.status = 'active' ORDER BY st.handle LIMIT 100`); err != nil {
			return err
		}
		if out.Moderators, err = refs(refSQL + `g.user_id LEFT JOIN streamers st ON st.user_id = u.id
			WHERE g.streamer_id = $1 AND g.status = 'active' ORDER BY g.created_at LIMIT 100`); err != nil {
			return err
		}

		rows, err = tx.Query(ctx, `SELECT provider, status FROM integration_connections WHERE streamer_id = $1 ORDER BY provider`, id)
		if err != nil {
			return err
		}
		for rows.Next() {
			var i dto.AdminIntegration
			if err := rows.Scan(&i.Provider, &i.Status); err != nil {
				rows.Close()
				return err
			}
			out.Integrations = append(out.Integrations, i)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		overrides, err := plan.Overrides(ctx, tx, id)
		if err != nil {
			return err
		}
		for _, o := range overrides {
			out.Overrides = append(out.Overrides, overrideDTO(o))
		}
		active, err := plan.ActiveOverrides(ctx, tx, id, now)
		if err != nil {
			return err
		}
		out.Plan = planDTO(h.plans.Compute(active, now))
		return audit.Write(ctx, tx, audit.Entry{AdminID: adminID(r), Action: audit.UserView, TargetKind: audit.TargetUser, TargetID: id})
	})
	switch {
	case errors.Is(err, errNotFound):
		notFound(w)
	case err != nil:
		h.fail(w, r, "user view", err)
	default:
		httpx.WriteJSON(w, http.StatusOK, out)
	}
}

// planSummary is the before/after of an override change in the audit row.
type planSummary struct {
	Plan   string     `json:"plan"`
	Source string     `json:"source"`
	Until  *time.Time `json:"until,omitempty"`
}

func summarize(e plan.Entitlements) planSummary {
	return planSummary{Plan: string(e.Plan), Source: e.Source, Until: e.Until}
}

// GrantPlan is POST /admin/api/users/{id}/plan (201 PlanOverride), audited as plan.grant or
// plan.trial with the entitlements before and after.
func (h *Handlers) GrantPlan(w http.ResponseWriter, r *http.Request) {
	userID := r.PathValue("id")
	if uuid.Validate(userID) != nil {
		notFound(w)
		return
	}
	var req dto.PlanOverrideCreate
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteDecodeError(w, err)
		return
	}
	reason, ok := reasonOf(w, req.Reason)
	if !ok {
		return
	}
	n := plan.NewOverride{UserID: userID, Kind: req.Kind, Plan: plan.Plan(req.Plan), ExpiresAt: req.ExpiresAt,
		Reason: reason, CreatedBy: adminID(r)}
	now := h.now()
	if err := n.Validate(now); err != nil {
		invalid(w, strings.TrimPrefix(err.Error(), plan.ErrInvalid.Error()+": "))
		return
	}
	ctx := r.Context()
	var created plan.Override
	err := h.inTx(ctx, func(tx pgx.Tx) error {
		before, err := plan.ActiveOverrides(ctx, tx, userID, now)
		if err != nil {
			return err
		}
		created, err = plan.CreateOverride(ctx, tx, n, now)
		if err != nil {
			return err
		}
		action := audit.PlanGrant
		if n.Kind == plan.KindTrial {
			action = audit.PlanTrial
		}
		after := make([]plan.Override, len(before)+1)
		copy(after, before)
		after[len(before)] = created
		return audit.Write(ctx, tx, audit.Entry{AdminID: adminID(r), Action: action, TargetKind: audit.TargetUser,
			TargetID: userID, Reason: reason, Summary: map[string]any{
				"overrideId": created.ID, "kind": n.Kind, "plan": n.Plan, "expiresAt": n.ExpiresAt,
				"before": summarize(h.plans.Compute(before, now)),
				"after":  summarize(h.plans.Compute(after, now)),
			}})
	})
	switch {
	case errors.Is(err, plan.ErrNotFound):
		notFound(w)
		return
	case err != nil:
		h.fail(w, r, "grant plan", err)
		return
	}
	h.plans.Invalidate(userID)
	httpx.WriteJSON(w, http.StatusCreated, overrideDTO(created))
}

// RevokeOverride is POST /admin/api/plan-overrides/{id}/revoke (204), audited as
// plan.revoke. 409 conflict when it was revoked before.
func (h *Handlers) RevokeOverride(w http.ResponseWriter, r *http.Request) {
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
	now := h.now()
	var userID string
	err := h.inTx(ctx, func(tx pgx.Tx) error {
		o, err := plan.RevokeOverride(ctx, tx, id, adminID(r), now)
		if err != nil {
			return err
		}
		userID = o.UserID
		after, err := plan.ActiveOverrides(ctx, tx, userID, now)
		if err != nil {
			return err
		}
		prev := o
		prev.RevokedAt = nil
		before := make([]plan.Override, len(after)+1)
		copy(before, after)
		before[len(after)] = prev
		return audit.Write(ctx, tx, audit.Entry{AdminID: adminID(r), Action: audit.PlanRevoke, TargetKind: audit.TargetPlanOverride,
			TargetID: id, Reason: reason, Summary: map[string]any{
				"userId": userID, "before": summarize(h.plans.Compute(before, now)), "after": summarize(h.plans.Compute(after, now)),
			}})
	})
	switch {
	case errors.Is(err, plan.ErrNotFound):
		notFound(w)
		return
	case errors.Is(err, plan.ErrAlreadyRevoked):
		httpx.WriteError(w, http.StatusConflict, dto.CodeConflict, "this override was revoked already")
		return
	case err != nil:
		h.fail(w, r, "revoke override", err)
		return
	}
	h.plans.Invalidate(userID)
	w.WriteHeader(http.StatusNoContent)
}
