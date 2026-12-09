package privacy

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auth"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db"
	"auc/backend/internal/platform/httpx"
)

// Intake limits (m5-design §6.1, §8.1). Buckets live in memory only: no address is stored.
type IntakeLimits struct {
	ReportPerIP, ReportGlobal   *httpx.KeyLimiter // 5 per hour per IP; 300 per hour overall
	PrivacyPerIP, PrivacyGlobal *httpx.KeyLimiter // 3 per day per IP; 50 per hour overall
	StatusPerIP                 *httpx.KeyLimiter // status checks: 30 per 10 minutes per IP
}

// DefaultIntakeLimits are the limits of the design.
func DefaultIntakeLimits() IntakeLimits {
	return IntakeLimits{
		ReportPerIP:   httpx.NewKeyLimiter(12*time.Minute, 5),
		ReportGlobal:  httpx.NewKeyLimiter(12*time.Second, 300),
		PrivacyPerIP:  httpx.NewKeyLimiter(8*time.Hour, 3),
		PrivacyGlobal: httpx.NewKeyLimiter(72*time.Second, 50),
		StatusPerIP:   httpx.NewKeyLimiter(20*time.Second, 30),
	}
}

// IntakeOptions configure Intake.
type IntakeOptions struct {
	Pool      *pgxpool.Pool
	Logger    *slog.Logger
	Turnstile *Turnstile // nil or without a secret: the forms answer 503
	Limits    IntakeLimits
	Now       func() time.Time
}

// Intake serves the public Report form and the privacy request intake (§6.1, §8.1):
// httpapi.ReportHandlers and httpapi.PrivacyHandlers. Nothing about the sender is stored or
// logged, except the Twitch identity a privacy request asks to prove.
type Intake struct {
	pool      *pgxpool.Pool
	logger    *slog.Logger
	turnstile *Turnstile
	limits    IntakeLimits
	now       func() time.Time
}

// NewIntake returns the intake handlers.
func NewIntake(o IntakeOptions) *Intake {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	def := DefaultIntakeLimits()
	if o.Limits.ReportPerIP == nil {
		o.Limits.ReportPerIP = def.ReportPerIP
	}
	if o.Limits.ReportGlobal == nil {
		o.Limits.ReportGlobal = def.ReportGlobal
	}
	if o.Limits.PrivacyPerIP == nil {
		o.Limits.PrivacyPerIP = def.PrivacyPerIP
	}
	if o.Limits.PrivacyGlobal == nil {
		o.Limits.PrivacyGlobal = def.PrivacyGlobal
	}
	if o.Limits.StatusPerIP == nil {
		o.Limits.StatusPerIP = def.StatusPerIP
	}
	return &Intake{pool: o.Pool, logger: o.Logger, turnstile: o.Turnstile, limits: o.Limits, now: o.Now}
}

// Run evicts idle limiter buckets until ctx is done.
func (h *Intake) Run(ctx context.Context) {
	for _, l := range []*httpx.KeyLimiter{h.limits.ReportPerIP, h.limits.ReportGlobal,
		h.limits.PrivacyPerIP, h.limits.PrivacyGlobal, h.limits.StatusPerIP} {
		go l.Run(ctx)
	}
}

// Field bounds.
const (
	maxTargetTextRunes = 200
	maxMessageRunes    = 1000
	maxDetailsRunes    = 1000
	maxListItems       = 10
	maxItemRunes       = 64
)

// ipKey is the limiter key of the client: its /32 or /64, never stored.
func ipKey(r *http.Request) string {
	ip := httpx.ClientIP(r.Context()).Unmap()
	if !ip.IsValid() {
		return "unknown"
	}
	bits := 32
	if ip.Is6() {
		bits = 64
	}
	p, err := ip.Prefix(bits)
	if err != nil {
		return "unknown"
	}
	return p.String()
}

// allow applies a per-IP and a global limit: 429 for the client, 503 busy for everyone.
func (h *Intake) allow(w http.ResponseWriter, r *http.Request, perIP, global *httpx.KeyLimiter) bool {
	now := h.now()
	if ok, wait := perIP.Allow(ipKey(r), now); !ok {
		retryAfter(w, wait)
		httpx.WriteError(w, http.StatusTooManyRequests, dto.CodeRateLimited, "too many requests")
		return false
	}
	if global != nil {
		if ok, wait := global.Allow("all", now); !ok {
			retryAfter(w, wait)
			httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeBusy, "too many requests right now; try again later")
			return false
		}
	}
	return true
}

func retryAfter(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(wait.Seconds())))))
}

// verify checks the Turnstile token: 400 turnstile_failed, or 503 when Cloudflare (or our
// configuration) cannot answer. Never accepts unverified.
func (h *Intake) verify(w http.ResponseWriter, r *http.Request, token string) bool {
	err := h.turnstile.Verify(r.Context(), token)
	switch {
	case err == nil:
		return true
	case errors.Is(err, ErrTurnstileFailed):
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeTurnstileFailed, "the challenge did not verify; try again")
	default:
		h.logger.WarnContext(r.Context(), "privacy: turnstile", "err", err, "request_id", httpx.RequestID(r.Context()))
		w.Header().Set("Retry-After", "10")
		httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "verification is unavailable; try again later")
	}
	return false
}

func (h *Intake) available(w http.ResponseWriter) bool {
	if h.turnstile.Enabled() {
		return true
	}
	httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "this form is not available")
	return false
}

func invalid(w http.ResponseWriter, msg string) {
	httpx.WriteError(w, http.StatusBadRequest, dto.CodeInvalid, msg)
}

// cleanText trims s and checks it is valid UTF-8 of at most maxRunes runes without control
// characters other than newlines and tabs (multiline fields).
func cleanText(s string, maxRunes int, multiline bool) (string, bool) {
	s = strings.TrimSpace(s)
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxRunes {
		return "", false
	}
	for _, c := range s {
		if unicode.IsControl(c) && !(multiline && (c == '\n' || c == '\t' || c == '\r')) {
			return "", false
		}
	}
	return s, true
}

// Create is POST /api/v1/reports (202 {id}).
func (h *Intake) Create(w http.ResponseWriter, r *http.Request) {
	if !h.available(w) {
		return
	}
	var req dto.ReportCreate
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteDecodeError(w, err)
		return
	}
	handle := auth.NormalizeHandle(req.Handle)
	if auth.CheckHandle(handle) == auth.HandleInvalid {
		invalid(w, "handle is not valid")
		return
	}
	var auctionID *string
	var lotNumber *int
	switch req.TargetKind {
	case dto.ReportTargetPage, dto.ReportTargetLive, dto.ReportTargetAuction, dto.ReportTargetLot, dto.ReportTargetNickname:
	default:
		invalid(w, "targetKind must be page, live, auction, lot or nickname")
		return
	}
	if req.AuctionID != "" {
		if uuid.Validate(req.AuctionID) != nil {
			invalid(w, "auctionId is not valid")
			return
		}
		a := strings.ToLower(req.AuctionID)
		auctionID = &a
	} else if req.TargetKind == dto.ReportTargetAuction || req.TargetKind == dto.ReportTargetLot {
		invalid(w, "auctionId is required for an auction or a lot")
		return
	}
	if req.LotNumber != nil {
		if *req.LotNumber < 1 || *req.LotNumber > 1_000_000 || auctionID == nil {
			invalid(w, "lotNumber needs an auctionId and must be positive")
			return
		}
		lotNumber = req.LotNumber
	} else if req.TargetKind == dto.ReportTargetLot {
		invalid(w, "lotNumber is required for a lot")
		return
	}
	targetText, ok := cleanText(req.TargetText, maxTargetTextRunes, false)
	if !ok {
		invalid(w, "targetText is too long")
		return
	}
	if req.TargetKind == dto.ReportTargetNickname && targetText == "" {
		invalid(w, "targetText is required for a nickname")
		return
	}
	switch req.Category {
	case dto.ReportOffensive, dto.ReportImpersonation, dto.ReportOther:
	default:
		invalid(w, "category must be offensive, impersonation or other")
		return
	}
	message, ok := cleanText(req.Message, maxMessageRunes, true)
	if !ok {
		invalid(w, "message is too long")
		return
	}
	locale := req.Locale
	switch locale {
	case "":
		locale = "en"
	case "en", "ru":
	default:
		invalid(w, "locale must be en or ru")
		return
	}

	if !h.allow(w, r, h.limits.ReportPerIP, h.limits.ReportGlobal) || !h.verify(w, r, req.TurnstileToken) {
		return
	}

	ctx := r.Context()
	var streamerID string
	err := h.pool.QueryRow(ctx, `SELECT user_id::text FROM streamers WHERE handle = $1`, handle).Scan(&streamerID)
	switch {
	case db.IsNoRows(err):
		httpx.WriteError(w, http.StatusNotFound, dto.CodeNotFound, "no such streamer")
		return
	case err != nil:
		h.fail(w, r, "load streamer", err)
		return
	}
	var text *string
	if targetText != "" {
		text = &targetText
	}
	id := uuid.Must(uuid.NewV7()).String()
	if _, err := h.pool.Exec(ctx, `
		INSERT INTO reports (id, streamer_id, target_kind, auction_id, lot_number, target_text, category, message, locale, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		id, streamerID, req.TargetKind, auctionID, lotNumber, text, req.Category, message, locale, h.now()); err != nil {
		h.fail(w, r, "insert report", err)
		return
	}
	h.logger.InfoContext(ctx, "report received", "report", id, "target_kind", req.TargetKind, "category", req.Category)
	httpx.WriteJSON(w, http.StatusAccepted, dto.ReportCreated{ID: id})
}

func (h *Intake) fail(w http.ResponseWriter, r *http.Request, what string, err error) {
	h.logger.ErrorContext(r.Context(), "privacy: "+what, "err", err, "request_id", httpx.RequestID(r.Context()))
	httpx.WriteError(w, http.StatusInternalServerError, dto.CodeInternal, "internal error")
}

// cleanList trims, drops empty items and duplicates (case-insensitive) and checks bounds.
func cleanList(items []string, minItems int) ([]string, bool) {
	out := make([]string, 0, len(items))
	seen := map[string]bool{}
	for _, it := range items {
		s, ok := cleanText(it, maxItemRunes, false)
		if !ok {
			return nil, false
		}
		if s == "" || seen[strings.ToLower(s)] {
			continue
		}
		seen[strings.ToLower(s)] = true
		out = append(out, s)
	}
	return out, len(out) >= minItems && len(out) <= maxListItems
}

// CreateRequest is POST /api/v1/privacy-requests (201 {id, statusToken}).
func (h *Intake) CreateRequest(w http.ResponseWriter, r *http.Request) {
	if !h.available(w) {
		return
	}
	var req dto.PrivacyRequestCreate
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteDecodeError(w, err)
		return
	}
	if req.Kind != dto.PrivacyErasure && req.Kind != dto.PrivacyAccess {
		invalid(w, "kind must be erasure or access")
		return
	}
	if len(req.Handles) > 2*maxListItems || len(req.Nicknames) > 2*maxListItems {
		invalid(w, "too many handles or nicknames")
		return
	}
	typed := make([]string, len(req.Handles))
	for i, hd := range req.Handles {
		typed[i] = strings.TrimPrefix(strings.TrimSpace(hd), "@")
	}
	handles, ok := cleanList(typed, 1)
	if !ok {
		invalid(w, "name 1 to 10 streamers, each at most 64 characters")
		return
	}
	nicknames, ok := cleanList(req.Nicknames, 0)
	if !ok {
		invalid(w, "name at most 10 nicknames, each at most 64 characters")
		return
	}
	details, ok := cleanText(req.Details, maxDetailsRunes, true)
	if !ok {
		invalid(w, "details are too long")
		return
	}

	ctx := r.Context()
	var twitchID, requester *string
	if req.VerifyTwitch {
		u, ok := auth.UserFrom(ctx)
		if !ok {
			httpx.WriteError(w, http.StatusUnauthorized, dto.CodeUnauthorized, "log in with Twitch to verify")
			return
		}
		var tid string
		err := h.pool.QueryRow(ctx, `SELECT provider_user_id FROM user_logins
			WHERE user_id = $1 AND provider = $2 ORDER BY last_login_at DESC LIMIT 1`, u.ID, auth.ProviderTwitch).Scan(&tid)
		switch {
		case db.IsNoRows(err):
			invalid(w, "this account has no Twitch login")
			return
		case err != nil:
			h.fail(w, r, "load twitch login", err)
			return
		}
		uid := u.ID
		twitchID, requester = &tid, &uid
	}

	if !h.allow(w, r, h.limits.PrivacyPerIP, h.limits.PrivacyGlobal) || !h.verify(w, r, req.TurnstileToken) {
		return
	}

	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	hash := sha256.Sum256(raw)
	var detailsArg *string
	if details != "" {
		detailsArg = &details
	}
	id := uuid.Must(uuid.NewV7()).String()
	if _, err := h.pool.Exec(ctx, `
		INSERT INTO privacy_requests (id, kind, status_token_hash, handles, nicknames, details, twitch_user_id, requester_user_id, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		id, req.Kind, hash[:], handles, nicknames, detailsArg, twitchID, requester, h.now()); err != nil {
		h.fail(w, r, "insert privacy request", err)
		return
	}
	h.logger.InfoContext(ctx, "privacy request received", "request", id, "kind", req.Kind, "verified", twitchID != nil)
	httpx.WriteJSON(w, http.StatusCreated, dto.PrivacyRequestCreated{ID: id, StatusToken: base64.RawURLEncoding.EncodeToString(raw)})
}

// RequestStatus is POST /api/v1/privacy-requests/status. An unknown id and a wrong token get
// the same 404, after the same work (one indexed read and a constant-time compare).
func (h *Intake) RequestStatus(w http.ResponseWriter, r *http.Request) {
	var req dto.PrivacyStatusRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteDecodeError(w, err)
		return
	}
	if !h.allow(w, r, h.limits.StatusPerIP, nil) {
		return
	}
	notFound := func() { httpx.WriteError(w, http.StatusNotFound, dto.CodeNotFound, "no such request") }
	raw, err := base64.RawURLEncoding.DecodeString(req.Token)
	if err != nil || len(raw) != 32 || uuid.Validate(req.ID) != nil {
		notFound()
		return
	}
	want := sha256.Sum256(raw)
	var st dto.PrivacyStatus
	var stored []byte
	err = h.pool.QueryRow(r.Context(), `SELECT kind, status, created_at, closed_at, status_token_hash
		FROM privacy_requests WHERE id = $1`, req.ID).Scan(&st.Kind, &st.Status, &st.CreatedAt, &st.ClosedAt, &stored)
	switch {
	case db.IsNoRows(err):
		stored = make([]byte, 32)
	case err != nil:
		h.fail(w, r, "load privacy request", err)
		return
	}
	if subtle.ConstantTimeCompare(stored, want[:]) != 1 {
		notFound()
		return
	}
	httpx.WriteJSON(w, http.StatusOK, st)
}
