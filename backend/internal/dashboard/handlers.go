package dashboard

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
	"auc/backend/internal/auth"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
)

// Limits of the dashboard queries (m5-design §5.2, PD5-27).
const (
	MaxRange     = 366*24*time.Hour + time.Hour // 366 local days; the hour is the end of summer time
	DefaultRange = 90 * 24 * time.Hour
	// Timeout is the statement budget of one dashboard request (privileged reads, §5.1).
	Timeout = 5 * time.Second
)

// Options configure a Handler.
type Options struct {
	Pool   *pgxpool.Pool
	Plans  Plans // required: the streamer's dashboard entitlement
	Logger *slog.Logger
	Now    func() time.Time // default time.Now
}

// Handler serves the dashboard and viewer-profile routes (m5-design §5); it implements
// httpapi.DashboardHandlers.
type Handler struct {
	o     Options
	store *Store
}

// NewHandler returns a Handler.
func NewHandler(o Options) *Handler {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Plans == nil {
		o.Plans = DefaultPlan("")
	}
	return &Handler{o: o, store: NewStore(o.Pool)}
}

// --- access -----------------------------------------------------------------------------

// grant is who the user is for the streamer whose dashboard they read.
type grant struct {
	StreamerID string
	Streamer   bool // the streamer themself; false = a moderator with View amounts
}

// qAccess resolves the streamer (by handle, or the user themself when $1 is empty) and the
// user's active moderator permissions for them.
const qAccess = `
SELECT st.user_id::text, u.blocked_at IS NOT NULL,
       (SELECT g.permissions FROM moderator_grants g
         WHERE g.streamer_id = st.user_id AND g.user_id = $2 AND g.status = 'active')
  FROM streamers st JOIN users u ON u.id = st.user_id
 WHERE ($1 = '' AND st.user_id = $2) OR ($1 <> '' AND st.handle = $1)`

// access runs the checks of §5.1 in order: session (401), handle (404), role (403
// forbidden), plan (403 plan_required). streamerOnly routes (viewer search and profile,
// M5-06) refuse moderators. It uses ctx (which already carries the single request budget)
// and writes the error and returns false when access is refused.
func (h *Handler) access(ctx context.Context, w http.ResponseWriter, r *http.Request, streamerOnly bool) (grant, bool) {
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, dto.CodeUnauthorized, "log in first")
		return grant{}, false
	}
	handle := strings.ToLower(r.URL.Query().Get("streamer"))
	var (
		streamerID string
		blocked    bool
		perms      *int64
	)
	err := h.o.Pool.QueryRow(ctx, qAccess, handle, u.ID).Scan(&streamerID, &blocked, &perms)
	switch {
	case errors.Is(err, pgx.ErrNoRows) && handle == "":
		httpx.WriteError(w, http.StatusForbidden, dto.CodeHandleRequired, "pick a handle first")
		return grant{}, false
	case errors.Is(err, pgx.ErrNoRows):
		httpx.WriteError(w, http.StatusNotFound, dto.CodeNotFound, "no such streamer")
		return grant{}, false
	case err != nil:
		h.fail(w, r, err)
		return grant{}, false
	}
	g := grant{StreamerID: streamerID, Streamer: streamerID == u.ID}
	if !g.Streamer {
		if streamerOnly || perms == nil || !auction.Permission(*perms).Has(auction.PermViewAmounts) {
			httpx.WriteError(w, http.StatusForbidden, dto.CodeForbidden, "you cannot read this dashboard")
			return grant{}, false
		}
		if blocked {
			httpx.WriteError(w, http.StatusForbidden, dto.CodeBlocked, "this streamer is blocked")
			return grant{}, false
		}
	}
	allowed, err := h.o.Plans.Dashboard(ctx, streamerID)
	if err != nil {
		h.fail(w, r, err)
		return grant{}, false
	}
	if !allowed {
		httpx.WriteError(w, http.StatusForbidden, dto.CodePlanRequired, "the dashboard needs Pro")
		return grant{}, false
	}
	return g, true
}

// fail answers an internal or database error: 400 for a time zone PostgreSQL does not know,
// 503 for a timeout, 500 otherwise.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	var pgErr *pgconn.PgError
	switch {
	case errors.As(err, &pgErr) && pgErr.Code == "22023" && strings.Contains(pgErr.Message, "time zone"):
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeBadRequest, "unknown time zone")
		return
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &pgErr) && pgErr.Code == "57014":
		w.Header().Set("Retry-After", "5")
		httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "the dashboard took too long; try a shorter range")
		return
	}
	h.o.Logger.Error("dashboard: request failed", "path", r.URL.Path, "err", err)
	httpx.WriteError(w, http.StatusInternalServerError, dto.CodeInternal, "internal error")
}

func badRequest(w http.ResponseWriter, msg string) {
	httpx.WriteError(w, http.StatusBadRequest, dto.CodeBadRequest, msg)
}

// --- figures ----------------------------------------------------------------------------

// parseFilter reads from, to, type and (when withTZ) tz of the common filter F.
func (h *Handler) parseFilter(v url.Values, streamerID string, withTZ bool) (Query, string) {
	q := Query{StreamerID: streamerID, TZ: "UTC", Type: v.Get("type")}
	now := h.o.Now()
	var err error
	q.To = now
	if s := v.Get("to"); s != "" {
		if q.To, err = time.Parse(time.RFC3339, s); err != nil {
			return q, "to must be an RFC 3339 time"
		}
	}
	q.From = q.To.Add(-DefaultRange)
	if s := v.Get("from"); s != "" {
		if q.From, err = time.Parse(time.RFC3339, s); err != nil {
			return q, "from must be an RFC 3339 time"
		}
	}
	if !q.From.Before(q.To) {
		return q, "from must be before to"
	}
	if q.To.Sub(q.From) > MaxRange {
		return q, "the range is at most 366 days"
	}
	if q.Type != "" && !validType(q.Type) {
		return q, "unknown auction type"
	}
	if withTZ {
		if tz := v.Get("tz"); tz != "" {
			if tz == "Local" || len(tz) > 64 {
				return q, "unknown time zone"
			}
			if _, err := time.LoadLocation(tz); err != nil {
				return q, "unknown time zone"
			}
			q.TZ = tz
		}
	}
	return q, ""
}

func validType(t string) bool {
	return slices.Contains(auction.BuiltinTypes, t) || auction.ValidateType(t, "label") == nil
}

func (h *Handler) run(ctx context.Context, w http.ResponseWriter, r *http.Request, f func(ctx context.Context) (any, error)) {
	out, err := f(ctx)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// Summary serves GET /api/v1/dashboard/summary.
func (h *Handler) Summary(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), Timeout)
	defer cancel()
	g, ok := h.access(ctx, w, r, false)
	if !ok {
		return
	}
	v := r.URL.Query()
	q, msg := h.parseFilter(v, g.StreamerID, true)
	if msg != "" {
		badRequest(w, msg)
		return
	}
	switch b := v.Get("bucket"); b {
	case "", dto.DashboardBucketWeek:
		q.Bucket = BucketWeek
	case dto.DashboardBucketMonth:
		q.Bucket = BucketMonth
	default:
		badRequest(w, "bucket must be week or month")
		return
	}
	h.run(ctx, w, r, func(ctx context.Context) (any, error) { return h.store.Summary(ctx, q) })
}

// Viewers serves GET /api/v1/dashboard/viewers.
func (h *Handler) Viewers(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), Timeout)
	defer cancel()
	g, ok := h.access(ctx, w, r, false)
	if !ok {
		return
	}
	v := r.URL.Query()
	q, msg := h.parseFilter(v, g.StreamerID, false)
	if msg != "" {
		badRequest(w, msg)
		return
	}
	q.Sort = cmp.Or(v.Get("sort"), dto.ViewerSortAmount)
	if _, ok := viewerOrders[q.Sort]; !ok {
		badRequest(w, "sort must be amount, bids, auctions or wins")
		return
	}
	h.run(ctx, w, r, func(ctx context.Context) (any, error) { return h.store.Viewers(ctx, q, g.Streamer) })
}

// Lots serves GET /api/v1/dashboard/lots.
func (h *Handler) Lots(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), Timeout)
	defer cancel()
	g, ok := h.access(ctx, w, r, false)
	if !ok {
		return
	}
	v := r.URL.Query()
	q, msg := h.parseFilter(v, g.StreamerID, false)
	if msg != "" {
		badRequest(w, msg)
		return
	}
	q.Type = "" // popular lots group by lot type only (§5.3: no type parameter)
	q.LotType = v.Get("lotType")
	if !validType(q.LotType) {
		badRequest(w, "lotType must be an auction type")
		return
	}
	q.Sort = cmp.Or(v.Get("sort"), dto.LotSortAuctions)
	if _, ok := lotOrders[q.Sort]; !ok {
		badRequest(w, "sort must be auctions, bidders, amount or wins")
		return
	}
	h.run(ctx, w, r, func(ctx context.Context) (any, error) { return h.store.Lots(ctx, q) })
}

// Winners serves GET /api/v1/dashboard/winners.
func (h *Handler) Winners(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), Timeout)
	defer cancel()
	g, ok := h.access(ctx, w, r, false)
	if !ok {
		return
	}
	v := r.URL.Query()
	q, msg := h.parseFilter(v, g.StreamerID, false)
	if msg != "" {
		badRequest(w, msg)
		return
	}
	if s := v.Get("cursor"); s != "" {
		c, err := decodeCursor(s)
		if err != nil {
			badRequest(w, "invalid cursor")
			return
		}
		q.Cursor = &c
	}
	h.run(ctx, w, r, func(ctx context.Context) (any, error) { return h.store.Winners(ctx, q) })
}

// --- viewer profile (M5-06, streamer only) -----------------------------------------------

// MaxSearch bounds the viewer search prefix in runes.
const MaxSearch = 64

// SearchViewers serves GET /api/v1/dashboard/viewers/search?q=.
func (h *Handler) SearchViewers(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), Timeout)
	defer cancel()
	g, ok := h.access(ctx, w, r, true)
	if !ok {
		return
	}
	prefix := r.URL.Query().Get("q")
	if n := utf8.RuneCountInString(prefix); n < 1 || n > MaxSearch || !utf8.ValidString(prefix) {
		badRequest(w, "q must be 1 to 64 characters")
		return
	}
	h.run(ctx, w, r, func(ctx context.Context) (any, error) { return h.store.SearchViewers(ctx, g.StreamerID, prefix) })
}

// Viewer serves GET /api/v1/dashboard/viewers/{participantId}.
func (h *Handler) Viewer(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), Timeout)
	defer cancel()
	g, ok := h.access(ctx, w, r, true)
	if !ok {
		return
	}
	parsedPID, err := uuid.Parse(r.PathValue("participantId"))
	if err != nil {
		httpx.WriteError(w, http.StatusNotFound, dto.CodeNotFound, "no such viewer")
		return
	}
	pid := parsedPID.String()
	var after *Cursor
	if s := r.URL.Query().Get("cursor"); s != "" {
		c, err := decodeCursor(s)
		if err != nil {
			badRequest(w, "invalid cursor")
			return
		}
		after = &c
	}
	out, err := h.store.Viewer(ctx, g.StreamerID, pid, after, h.o.Now())
	if errors.Is(err, ErrNotFound) {
		httpx.WriteError(w, http.StatusNotFound, dto.CodeNotFound, "no such viewer")
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// --- helpers ----------------------------------------------------------------------------

// maxCursor bounds a cursor: an RFC 3339 time, "|" and a UUID, base64url.
const maxCursor = 128

func encodeCursor(c Cursor) string {
	return base64.RawURLEncoding.EncodeToString([]byte(c.At.UTC().Format(time.RFC3339Nano) + "|" + c.ID))
}

func decodeCursor(s string) (Cursor, error) {
	if len(s) > maxCursor {
		return Cursor{}, errors.New("cursor too long")
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return Cursor{}, err
	}
	at, id, ok := strings.Cut(string(raw), "|")
	if !ok {
		return Cursor{}, errors.New("bad cursor")
	}
	parsedID, err := uuid.Parse(id)
	if err != nil {
		return Cursor{}, errors.New("bad cursor")
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return Cursor{}, err
	}
	return Cursor{At: t, ID: parsedID.String()}, nil
}

// escapeLike escapes the LIKE wildcards of s (escape character '\').
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// typeCounts is a count map as a list ordered by type (byte order), with each custom type's
// label from labels (built-in types have none).
func typeCounts(m map[string]int, labels map[string]string) []dto.TypeCount {
	out := make([]dto.TypeCount, 0, len(m))
	for _, t := range sortedKeys(m) {
		out = append(out, dto.TypeCount{Type: t, TypeLabel: labels[t], Count: m[t]})
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}

func sortDays(d []dto.DayCount) {
	slices.SortFunc(d, func(x, y dto.DayCount) int { return cmp.Compare(x.Date, y.Date) })
}
