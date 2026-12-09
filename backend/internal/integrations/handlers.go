package integrations

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"auc/backend/internal/auth"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db"
	"auc/backend/internal/platform/httpx"
)

// Handler serves /api/v1/integrations (m3-design §7.1); it implements
// httpapi.IntegrationHandlers. The router mounts it behind the session middleware and the
// origin check and requires a user on every route but Connect and Callback, which redirect
// to /login themselves. Per-user limits are applied here (in memory, per instance): connect
// 5 per minute, rewards PUT burst 3 then 1 per 2 s (§7.1), check 1 per 10 s, listening
// burst 3 then 1 per 2 s.
type Handler struct {
	svc *Service
}

// Handler returns the HTTP handlers.
func (s *Service) Handler() *Handler { return &Handler{svc: s} }

// limited answers 429 when key has no token left in l.
func (h *Handler) limited(w http.ResponseWriter, l *httpx.KeyLimiter, key string) bool {
	ok, wait := l.Allow(key, h.svc.now())
	if ok {
		return false
	}
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(wait.Seconds())))))
	httpx.WriteError(w, http.StatusTooManyRequests, dto.CodeRateLimited, "too many requests")
	return true
}

func (h *Handler) user(w http.ResponseWriter, r *http.Request) (auth.User, bool) {
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, dto.CodeUnauthorized, "log in first")
	}
	return u, ok
}

var errUserBlocked = errors.New("integrations: user is blocked")

func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errNoConnection) {
		httpx.WriteError(w, http.StatusConflict, dto.CodeNotConnected, "Twitch is not connected")
		return
	}
	if errors.Is(err, errUserBlocked) {
		httpx.WriteError(w, http.StatusForbidden, dto.CodeBlocked, "account is blocked")
		return
	}
	h.svc.opts.Logger.ErrorContext(r.Context(), "integrations", "err", err, "request_id", httpx.RequestID(r.Context()))
	httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "try again")
}

// List handles GET /api/v1/integrations → dto.IntegrationList.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	u, ok := h.user(w, r)
	if !ok {
		return
	}
	it, err := h.svc.integration(r.Context(), u.ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, dto.IntegrationList{Items: []dto.Integration{it}})
}

// integration is the streamer's Twitch item (not connected: Connected false).
func (s *Service) integration(ctx context.Context, streamerID string) (dto.Integration, error) {
	c, err := s.connByStreamer(ctx, s.opts.Pool, streamerID)
	if errors.Is(err, errNoConnection) {
		return dto.Integration{Provider: dto.ProviderTwitch}, nil
	}
	if err != nil {
		return dto.Integration{}, err
	}
	unsettled, err := s.unsettled(ctx, streamerID)
	if err != nil {
		return dto.Integration{}, err
	}
	at := c.CreatedAt.UTC()
	return dto.Integration{
		Provider: dto.ProviderTwitch, Connected: true, Status: c.Status, ErrorCode: c.ErrorCode, Login: c.Login,
		Listening: c.Listening, Version: c.Version, Unsettled: unsettled, ConnectedAt: &at,
	}, nil
}

// unsettled counts open redemptions of ended auctions (delivered, UNFULFILLED, no change
// requested) — the redemptions page's "unsettled" view.
func (s *Service) unsettled(ctx context.Context, streamerID string) (int, error) {
	var n int
	err := s.opts.Pool.QueryRow(ctx, `SELECT count(*) FROM inbox i JOIN auctions a ON a.id = i.auction_id
		WHERE i.streamer_id = $1 AND i.state = 'delivered' AND a.status = 'ended'
		  AND i.redemption_status = 'unfulfilled' AND i.status_wanted IS NULL`, streamerID).Scan(&n)
	return n, err
}

// PutListening handles PUT /api/v1/integrations/twitch/listening {listening} →
// dto.Integration. Off hides the rewards (is_enabled=false, m3-design §11 item 5).
func (h *Handler) PutListening(w http.ResponseWriter, r *http.Request) {
	u, ok := h.user(w, r)
	if !ok {
		return
	}
	if h.limited(w, h.svc.listeningLimit, u.ID) {
		return
	}
	var req dto.ListeningRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteDecodeError(w, err)
		return
	}
	if err := h.svc.SetListening(r.Context(), u.ID, req.Listening); err != nil {
		h.fail(w, r, err)
		return
	}
	it, err := h.svc.integration(r.Context(), u.ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, it)
}

// SetListening switches listening; active ↔ paused follows it, other statuses stay.
func (s *Service) SetListening(ctx context.Context, streamerID string, listening bool) error {
	var connID, broadcasterID string
	var version int
	// The change and its apply job commit together (a lost job would leave the rewards as
	// they were until reconcile). Enabling listening serializes with admin.blockTx on the
	// user row lock so an in-flight enable cannot re-enable listening after a block commits.
	err := db.InTx(ctx, s.opts.Pool, func(tx pgx.Tx) error {
		if listening {
			var blocked bool
			err := tx.QueryRow(ctx, `SELECT blocked_at IS NOT NULL FROM users WHERE id = $1 FOR UPDATE`, streamerID).Scan(&blocked)
			if isNoRows(err) || (err == nil && blocked) {
				return errUserBlocked
			}
			if err != nil {
				return err
			}
		}
		err := tx.QueryRow(ctx, `UPDATE integration_connections SET listening = $2,
			status = CASE WHEN $2 AND status = 'paused' THEN 'active'
			              WHEN NOT $2 AND status = 'active' THEN 'paused' ELSE status END,
			status_since = CASE WHEN ($2 AND status = 'paused') OR (NOT $2 AND status = 'active') THEN now() ELSE status_since END,
			version = version + 1, updated_at = now()
			WHERE streamer_id = $1 AND provider = 'twitch'
			RETURNING id::text, provider_user_id, version`, streamerID, listening).Scan(&connID, &broadcasterID, &version)
		if isNoRows(err) {
			return errNoConnection
		}
		if err != nil {
			return err
		}
		return s.enqueueApply(ctx, tx, connID)
	})
	if err != nil {
		return err
	}
	s.forgetBroadcaster(broadcasterID)
	s.notify(streamerID, version)
	return nil
}

// Check handles POST /api/v1/integrations/twitch/check → 202 (reruns twitch.setup).
func (h *Handler) Check(w http.ResponseWriter, r *http.Request) {
	u, ok := h.user(w, r)
	if !ok {
		return
	}
	if h.limited(w, h.svc.checkLimit, u.ID) {
		return
	}
	if err := h.svc.Check(r.Context(), u.ID); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// Check reruns the setup (with backfill) of a connection that still has tokens.
func (s *Service) Check(ctx context.Context, streamerID string) error {
	c, err := s.connByStreamer(ctx, s.opts.Pool, streamerID)
	if err != nil {
		return err
	}
	if !c.hasTokens() {
		return s.repairTokenless(ctx, c.ID) // needs_reauth: only reconnecting helps
	}
	// The card shows "Reconnecting…" until the setup succeeds (or fails visibly).
	if err := s.setStatus(ctx, c.ID, StatusReconnecting, ""); err != nil {
		return err
	}
	return s.enqueueSetupNow(ctx, nil, c.ID, true)
}

// Disconnect handles DELETE /api/v1/integrations/twitch[?force=true] → 204.
func (h *Handler) Disconnect(w http.ResponseWriter, r *http.Request) {
	u, ok := h.user(w, r)
	if !ok {
		return
	}
	// Lock wait, the bounded Twitch part and the delete: past the server's write timeout.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5*time.Second + disconnectBudget + 15*time.Second))
	n, err := h.svc.Disconnect(r.Context(), u.ID, r.URL.Query().Get("force") == "true")
	var open *errUnsettled
	switch {
	case errors.As(err, &open):
		httpx.WriteJSON(w, http.StatusConflict, dto.ErrorBody{Code: dto.CodeUnsettledRedemptions,
			Message: "some channel-point redemptions are not settled yet", Count: &n,
			Ended: &open.ended, Live: &open.live, InProgress: &open.inProgress})
	case errors.Is(err, errBusy):
		w.Header().Set("Retry-After", "5")
		httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeBusy, "the Twitch connection is busy; try again")
	case err != nil:
		h.fail(w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// errUnsettled refuses a disconnect: n open redemptions, split as in dto.ErrorBody.
type errUnsettled struct{ n, ended, live, inProgress int }

func (e *errUnsettled) Error() string { return "integrations: unsettled redemptions" }

// GetRewards handles GET /api/v1/integrations/twitch/rewards → dto.TwitchRewards.
func (h *Handler) GetRewards(w http.ResponseWriter, r *http.Request) {
	u, ok := h.user(w, r)
	if !ok {
		return
	}
	out, err := h.svc.rewardsDTO(r.Context(), u.ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (s *Service) rewardsDTO(ctx context.Context, streamerID string) (dto.TwitchRewards, error) {
	c, err := s.connByStreamer(ctx, s.opts.Pool, streamerID)
	if err != nil {
		return dto.TwitchRewards{}, err
	}
	rows, err := s.rewards(ctx, s.opts.Pool, c.ID)
	if err != nil {
		return dto.TwitchRewards{}, err
	}
	out := dto.TwitchRewards{Version: c.ConfigVersion, Prefix: c.Config.Prefix, InputRequired: c.Config.InputRequired,
		Prompt: c.Config.Prompt, BindToTimer: c.Config.BindToTimer, Rewards: make([]dto.TwitchReward, 0, len(rows))}
	for _, r := range rows {
		out.Rewards = append(out.Rewards, dto.TwitchReward{Cost: r.Cost, Color: r.Color, Title: r.Title, State: r.State,
			ErrorCode: r.ErrorCode, Enabled: r.Enabled != nil && *r.Enabled, Paused: r.Paused != nil && *r.Paused})
	}
	return out, nil
}

// PutRewards handles PUT /api/v1/integrations/twitch/rewards dto.TwitchRewardsWrite →
// dto.TwitchRewards, synchronously applied on Twitch within 15 s (m3-design §5.4).
func (h *Handler) PutRewards(w http.ResponseWriter, r *http.Request) {
	u, ok := h.user(w, r)
	if !ok {
		return
	}
	if h.limited(w, h.svc.rewardsLimit, u.ID) {
		return
	}
	var req dto.TwitchRewardsWrite
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteDecodeError(w, err)
		return
	}
	set := RewardSet{Version: req.Version, Prefix: req.Prefix, InputRequired: req.InputRequired, Prompt: req.Prompt,
		BindToTimer: req.BindToTimer}
	for _, sp := range req.Rewards {
		set.Rewards = append(set.Rewards, RewardSpec{Cost: sp.Cost, Color: sp.Color})
	}
	// The save outlives a client that gives up: the rows are stored before Twitch is called.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), h.svc.opts.RewardsBudget+3*time.Second)
	defer cancel()
	// Rows not reached in the budget are answered as pending; the write deadline still
	// covers the whole handler should the database be slow.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(h.svc.opts.RewardsBudget + 10*time.Second))
	err := h.svc.SaveRewards(ctx, u.ID, set)
	var se *SetError
	switch {
	case errors.As(err, &se) && se.Code == "conflict":
		v := int64(se.Version)
		httpx.WriteJSON(w, http.StatusConflict, dto.ErrorBody{Code: dto.CodeConflict, Message: se.Message, Seq: &v})
		return
	case errors.As(err, &se):
		httpx.WriteError(w, http.StatusBadRequest, se.Code, se.Message)
		return
	case err != nil:
		h.fail(w, r, err)
		return
	}
	out, err := h.svc.rewardsDTO(ctx, u.ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}
