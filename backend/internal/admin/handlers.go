// Package admin serves the admin API on the admin host (docs/architecture/m5-design.md §7,
// §8): user lookup, plan overrides, blocking, the reports queue, privacy requests and the
// audit log. Every write, and every read of personal data, commits in the same transaction
// as its admin_audit row (V6); a failed audit write fails the request.
package admin

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auth"
	"auc/backend/internal/billing/plan"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db"
	"auc/backend/internal/platform/httpx"
)

// Options configure Handlers.
type Options struct {
	Pool     *pgxpool.Pool
	Logger   *slog.Logger
	Plans    *plan.Service
	Login    *auth.AdminLogin // login, callback, logout
	Sessions *auth.AdminSessions
	Effects  BlockEffects // after a block or unblock commits
	Jobs     Jobs         // privacy.erase (River)
	Live     LiveState    // the engine, for the access export
	Now      func() time.Time
}

// Handlers implement httpapi.AdminHandlers.
type Handlers struct {
	pool    *pgxpool.Pool
	logger  *slog.Logger
	plans   *plan.Service
	login   *auth.AdminLogin
	effects BlockEffects
	jobs    Jobs
	live    LiveState
	now     func() time.Time
}

// New returns the admin handlers.
func New(o Options) *Handlers {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
		if o.Sessions != nil {
			o.Now = o.Sessions.Now
		}
	}
	return &Handlers{pool: o.Pool, logger: o.Logger, plans: o.Plans, login: o.Login, effects: o.Effects,
		jobs: o.Jobs, live: o.Live, now: o.Now}
}

// Login is GET /admin/api/auth/login.
func (h *Handlers) Login(w http.ResponseWriter, r *http.Request) { h.login.Login(w, r) }

// Callback is GET /admin/api/auth/callback.
func (h *Handlers) Callback(w http.ResponseWriter, r *http.Request) { h.login.Callback(w, r) }

// Logout is POST /admin/api/auth/logout.
func (h *Handlers) Logout(w http.ResponseWriter, r *http.Request) { h.login.Logout(w, r) }

// adminID is the acting admin's user id (the router's admin check ran).
func adminID(r *http.Request) string {
	u, _ := auth.UserFrom(r.Context())
	return u.ID
}

// inTx runs fn in a transaction (the audit row commits with the work it records).
func (h *Handlers) inTx(ctx context.Context, fn func(pgx.Tx) error) error {
	return db.InTx(ctx, h.pool, fn)
}

func (h *Handlers) fail(w http.ResponseWriter, r *http.Request, what string, err error) {
	h.logger.ErrorContext(r.Context(), "admin: "+what, "err", err, "request_id", httpx.RequestID(r.Context()))
	httpx.WriteError(w, http.StatusInternalServerError, dto.CodeInternal, "internal error")
}

func invalid(w http.ResponseWriter, msg string) {
	httpx.WriteError(w, http.StatusBadRequest, dto.CodeInvalid, msg)
}

func notFound(w http.ResponseWriter) {
	httpx.WriteError(w, http.StatusNotFound, dto.CodeNotFound, "not found")
}

// errNotFound is returned from a transaction to answer 404 after rolling back.
var errNotFound = errors.New("admin: not found")

// reasonOf validates a reason (1–500 runes) and answers 400 when it is not.
func reasonOf(w http.ResponseWriter, reason string) (string, bool) {
	reason = strings.TrimSpace(reason)
	if err := plan.ValidateReason(reason); err != nil {
		invalid(w, "a reason of 1 to 500 characters is required")
		return "", false
	}
	return reason, true
}

// Me is GET /admin/api/me.
func (h *Handlers) Me(w http.ResponseWriter, r *http.Request) {
	s, ok := auth.AdminSessionFrom(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, dto.CodeUnauthorized, "admin login required")
		return
	}
	var name string
	err := h.pool.QueryRow(r.Context(), `SELECT COALESCE((SELECT display_name FROM user_logins
		WHERE user_id = $1 ORDER BY last_login_at DESC LIMIT 1), '')`, s.User.ID).Scan(&name)
	if err != nil {
		h.fail(w, r, "me", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, dto.AdminMe{UserID: s.User.ID, Name: name, SessionAgeS: int64(s.Age(h.now()).Seconds())})
}

func planDTO(e plan.Entitlements) dto.AdminPlan {
	return dto.AdminPlan{Plan: string(e.Plan), Source: e.Source, Until: e.Until}
}

func overrideDTO(o plan.Override) dto.PlanOverride {
	return dto.PlanOverride{ID: o.ID, UserID: o.UserID, Kind: o.Kind, Plan: string(o.Plan), StartsAt: o.StartsAt,
		ExpiresAt: o.ExpiresAt, Reason: o.Reason, CreatedBy: o.CreatedBy, CreatedAt: o.CreatedAt,
		RevokedAt: o.RevokedAt, RevokedBy: o.RevokedBy}
}
