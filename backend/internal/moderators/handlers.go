package moderators

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/auth"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/crypto"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/realtime"
	"auc/backend/internal/twitch"
)

// Notifier tells the engine that a streamer's grants changed (m4-design §6.2).
type Notifier interface {
	GrantsChanged(streamerID string)
}

// NopNotifier ignores every notification.
type NopNotifier struct{}

func (NopNotifier) GrantsChanged(string) {}

// HandlerOptions configure a Handler.
type HandlerOptions struct {
	Store         *Store
	Logger        *slog.Logger
	PublicBaseURL *url.URL // the invite link is {PublicBaseURL}/invite#t=<token>
	MaxModerators int      // the plan's active moderator limit; 0 = unlimited
	Notifier      Notifier // default NopNotifier
	// Live returns the streamer's live auction, nil if none; Display the display settings
	// that apply on moderators' screens.
	Live        func(ctx context.Context, streamerID string) (*dto.AuctionSummary, error)
	Display     func(ctx context.Context, streamerID string) (dto.DisplayView, error)
	PublishUser func(userID string, msg realtime.ServerMessage)
	Now         func() time.Time // default time.Now

	// The Twitch import (m4-design §2.3; importflow.go). A nil Twitch (credentials not set)
	// answers every import twitch_unavailable.
	Twitch        *twitch.Client
	Keyring       *crypto.Keyring // seals the import state cookie
	SecureCookies bool            // __Host- cookie, Secure
	PKCE          bool            // TWITCH_PKCE
	Metrics       *Metrics        // default unregistered
	// ImportLimit limits import starts per user; default 5 a minute.
	ImportLimit *httpx.KeyLimiter
	// HasChannelConnection reports whether the streamer has a channel-points connection (M3)
	// with tokens for Twitch channel twitchID ("" = the channel is unknown: any). The import
	// then keeps its grant instead of revoking it, as M3 does (m3-design §5.2): whether a
	// revoke reaches the other grant of the same client is undocumented. An error counts as
	// connected. nil = never connected.
	HasChannelConnection func(ctx context.Context, streamerID, twitchID string) (bool, error)
}

// Handler serves the moderator routes (m4-design §7.1, §7.2); it implements
// httpapi.ModeratorHandlers.
type Handler struct {
	o HandlerOptions
	// Preview and accept share one budget (security.md: 10 per minute per IP and per user).
	inviteIP, inviteUser *httpx.KeyLimiter
}

// listChanged tells the streamer's connections (Settings in any tab) that their moderators
// list changed: a moderators message, after the commit (m4-design §7.3).
func listChanged(publish func(userID string, msg realtime.ServerMessage), streamerID string) {
	publish(streamerID, realtime.ServerMessage{Type: realtime.MsgModerators, StreamerID: streamerID})
}

// NewHandler returns a Handler; zero optional fields get defaults.
func NewHandler(o HandlerOptions) *Handler {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Notifier == nil {
		o.Notifier = NopNotifier{}
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.PublishUser == nil { // nil Live and Display are handled where they are used
		o.PublishUser = func(string, realtime.ServerMessage) {}
	}
	if o.Metrics == nil {
		o.Metrics = NewMetrics()
	}
	if o.ImportLimit == nil {
		o.ImportLimit = httpx.NewKeyLimiter(12*time.Second, 5)
	}
	return &Handler{
		o:        o,
		inviteIP: httpx.NewKeyLimiter(6*time.Second, 10), inviteUser: httpx.NewKeyLimiter(6*time.Second, 10),
	}
}

// Run runs the handler's background work until ctx ends.
func (h *Handler) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, l := range []*httpx.KeyLimiter{h.inviteIP, h.inviteUser, h.o.ImportLimit} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l.Run(ctx)
		}()
	}
	wg.Wait()
}

// inviteLimited answers 429 when the client address or the user has no token left in the
// shared preview/accept budget; both must allow.
func (h *Handler) inviteLimited(w http.ResponseWriter, r *http.Request, userID string) bool {
	now := h.o.Now()
	ok1, wait1 := h.inviteIP.Allow(httpx.ClientIP(r.Context()).String(), now)
	ok2, wait2 := h.inviteUser.Allow(userID, now)
	if ok1 && ok2 {
		return false
	}
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(max(wait1, wait2).Seconds())))))
	httpx.WriteError(w, http.StatusTooManyRequests, dto.CodeRateLimited, "too many requests")
	return true
}

// inviteToken limits, then reads the token of a preview or accept request; false = answered.
func (h *Handler) inviteToken(w http.ResponseWriter, r *http.Request) (auth.User, string, bool) {
	w.Header().Set("Cache-Control", "no-store")
	u, ok := h.user(w, r)
	if !ok || h.inviteLimited(w, r, u.ID) {
		return u, "", false
	}
	var req dto.InviteToken
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteDecodeError(w, err)
		return u, "", false
	}
	return u, req.Token, true
}

// PreviewInvite handles POST /api/v1/invites/preview {token} → dto.InvitePreview. Every
// token that is not an open invite looks the same: 404 invite_invalid (m4-design §2.2).
func (h *Handler) PreviewInvite(w http.ResponseWriter, r *http.Request) {
	_, token, ok := h.inviteToken(w, r)
	if !ok {
		return
	}
	p, err := h.o.Store.PreviewInvite(r.Context(), token)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toPreview(p))
}

// AcceptInvite handles POST /api/v1/invites/accept {token} → dto.Moderating. After the
// commit the engine is told the grants changed, the user's connections get an access
// message (m4-design §6.2) and the streamer's a moderators message (§7.3); a failing lookup of the live auction or the display settings is
// logged and answered with what is known, as the grant is already in force.
func (h *Handler) AcceptInvite(w http.ResponseWriter, r *http.Request) {
	u, token, ok := h.inviteToken(w, r)
	if !ok {
		return
	}
	m, err := h.o.Store.AcceptInvite(r.Context(), token, u.ID, h.o.MaxModerators)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.o.Notifier.GrantsChanged(m.StreamerID)
	h.o.PublishUser(u.ID, realtime.ServerMessage{
		Type: realtime.MsgAccess, StreamerID: m.StreamerID, Role: realtime.AccessRoleModerator,
		Permissions: m.Permissions.Names(), Preset: string(m.Preset),
	})
	listChanged(h.o.PublishUser, m.StreamerID)
	out := toModerating(m)
	h.fillModerating(r, &out)
	httpx.WriteJSON(w, http.StatusOK, out)
}

// fillModerating sets the live auction and display settings of the streamer; a failing
// lookup is logged and leaves the field as it is.
func (h *Handler) fillModerating(r *http.Request, out *dto.Moderating) {
	if h.o.Live != nil {
		if live, err := h.o.Live(r.Context(), out.StreamerID); err != nil {
			h.o.Logger.ErrorContext(r.Context(), "moderators: live auction", "err", err, "request_id", httpx.RequestID(r.Context()))
		} else {
			out.LiveAuction = live
		}
	}
	if h.o.Display != nil {
		if display, err := h.o.Display(r.Context(), out.StreamerID); err != nil {
			h.o.Logger.ErrorContext(r.Context(), "moderators: display", "err", err, "request_id", httpx.RequestID(r.Context()))
		} else {
			out.Display = display
		}
	}
}

func (h *Handler) user(w http.ResponseWriter, r *http.Request) (auth.User, bool) {
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, dto.CodeUnauthorized, "log in first")
	}
	return u, ok
}

// fail maps a store error to its response; anything unexpected is logged (never the request
// body) and answered 503.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	var le *LimitError
	var ce *ConflictError
	switch {
	case errors.Is(err, ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, dto.CodeNotFound, "not found")
	case errors.Is(err, ErrNotStreamer):
		httpx.WriteError(w, http.StatusForbidden, dto.CodeHandleRequired, "pick a handle first")
	case errors.Is(err, ErrBadRequest):
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeInvalid, "invalid request")
	case errors.Is(err, ErrInviteInvalid):
		httpx.WriteError(w, http.StatusNotFound, dto.CodeInviteInvalid, "this invite is not valid")
	case errors.Is(err, ErrInviteUsed):
		httpx.WriteError(w, http.StatusConflict, dto.CodeInviteUsed, "this invite was already used")
	case errors.Is(err, ErrOwnInvite):
		httpx.WriteError(w, http.StatusConflict, dto.CodeOwnInvite, "this is your own invite")
	case errors.Is(err, ErrAlreadyModerator):
		httpx.WriteError(w, http.StatusConflict, dto.CodeAlreadyModerator, "you already moderate this streamer")
	case errors.Is(err, ErrTooManyInvites):
		w.Header().Set("Retry-After", "3600")
		httpx.WriteError(w, http.StatusTooManyRequests, dto.CodeRateLimited, "too many invites created today")
	case errors.As(err, &ce):
		seq := int64(ce.Current)
		httpx.WriteJSON(w, http.StatusConflict, dto.ErrorBody{Code: dto.CodeConflict, Message: "the moderator changed; reload", Seq: &seq})
	case errors.As(err, &le):
		httpx.WriteJSON(w, http.StatusConflict, dto.ErrorBody{Code: dto.CodeLimit, Message: "limit reached", Limit: le.Limit})
	default:
		h.o.Logger.ErrorContext(r.Context(), "moderators", "err", err, "request_id", httpx.RequestID(r.Context()))
		httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "try again")
	}
}

// List handles GET /api/v1/moderators → dto.ModeratorList.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	u, ok := h.user(w, r)
	if !ok {
		return
	}
	if err := h.o.Store.RequireStreamer(r.Context(), u.ID); err != nil {
		h.fail(w, r, err)
		return
	}
	grants, invites, err := h.o.Store.List(r.Context(), u.ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := dto.ModeratorList{
		Items: make([]dto.Moderator, 0, len(grants)), Invites: make([]dto.Invite, 0, len(invites)), Limit: h.o.MaxModerators,
	}
	for _, g := range grants {
		out.Items = append(out.Items, toModerator(g))
	}
	for _, i := range invites {
		out.Invites = append(out.Invites, toInvite(i))
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// CreateInvite handles POST /api/v1/moderators/invites {preset, permissions} →
// 201 dto.InviteCreated. A named preset with no permissions listed grants the preset's set;
// listed permissions are taken as sent (the stored preset stays the one picked, m4-design §3.2).
func (h *Handler) CreateInvite(w http.ResponseWriter, r *http.Request) {
	u, ok := h.user(w, r)
	if !ok {
		return
	}
	var req dto.InviteCreate
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteDecodeError(w, err)
		return
	}
	preset := auction.Preset(req.Preset)
	perms, err := auction.ParsePermissions(req.Permissions)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeInvalid, err.Error())
		return
	}
	if p, named := auction.Presets[preset]; named && len(req.Permissions) == 0 {
		perms = p
	}
	inv, token, err := h.o.Store.CreateInvite(r.Context(), u.ID, preset, perms)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	listChanged(h.o.PublishUser, u.ID) // other tabs (the message never carries the URL)
	httpx.WriteJSON(w, http.StatusCreated, dto.InviteCreated{Invite: toInvite(inv), URL: InviteURL(h.o.PublicBaseURL, token)})
}

// RevokeInvite handles DELETE /api/v1/moderators/invites/{id} → 204; the streamer's other
// tabs get a moderators message.
func (h *Handler) RevokeInvite(w http.ResponseWriter, r *http.Request) {
	u, ok := h.user(w, r)
	if !ok {
		return
	}
	if err := h.o.Store.RequireStreamer(r.Context(), u.ID); err != nil {
		h.fail(w, r, err)
		return
	}
	if err := h.o.Store.RevokeInvite(r.Context(), u.ID, r.PathValue("id")); err != nil {
		h.fail(w, r, err)
		return
	}
	listChanged(h.o.PublishUser, u.ID)
	w.WriteHeader(http.StatusNoContent)
}

// Update handles PUT /api/v1/moderators/{id} {version, preset, permissions} → dto.Moderator.
// A named preset with no permissions listed grants the preset's set. Listed permissions are
// stored as sent; the preset stored is the named one the streamer picked (the UI shows
// "Co-host (changed)" when the bits differ, m4-design §3.2), or with "custom" the preset they
// amount to (auction.PresetOf, so "custom" only when no preset matches). The engine is told,
// an active moderator's connections get their new access (a pending import has no
// connections) and the streamer's a moderators message.
func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	u, ok := h.user(w, r)
	if !ok {
		return
	}
	var req dto.ModeratorUpdate
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteDecodeError(w, err)
		return
	}
	perms, err := auction.ParsePermissions(req.Permissions)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeInvalid, err.Error())
		return
	}
	preset := auction.Preset(req.Preset)
	if len(req.Permissions) == 0 {
		p, named := auction.Presets[preset]
		if !named {
			httpx.WriteError(w, http.StatusBadRequest, dto.CodeInvalid, "name a preset or list permissions")
			return
		}
		perms = p
	} else if _, named := auction.Presets[preset]; !named {
		preset = auction.PresetOf(perms)
	}
	if err := h.o.Store.RequireStreamer(r.Context(), u.ID); err != nil {
		h.fail(w, r, err)
		return
	}
	m, err := h.o.Store.Update(r.Context(), u.ID, r.PathValue("id"), req.Version, preset, perms)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.o.Notifier.GrantsChanged(u.ID)
	if m.UserID != "" {
		h.o.PublishUser(m.UserID, realtime.ServerMessage{
			Type: realtime.MsgAccess, StreamerID: u.ID, Role: realtime.AccessRoleModerator,
			Permissions: m.Permissions.Names(), Preset: string(m.Preset),
		})
	}
	listChanged(h.o.PublishUser, u.ID)
	httpx.WriteJSON(w, http.StatusOK, toModerator(m))
}

// Remove handles DELETE /api/v1/moderators/{id} → 204; the removed moderator's connections
// get access role none (a pending import has none), the streamer's a moderators message.
func (h *Handler) Remove(w http.ResponseWriter, r *http.Request) {
	u, ok := h.user(w, r)
	if !ok {
		return
	}
	if err := h.o.Store.RequireStreamer(r.Context(), u.ID); err != nil {
		h.fail(w, r, err)
		return
	}
	userID, err := h.o.Store.Remove(r.Context(), u.ID, r.PathValue("id"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.o.Notifier.GrantsChanged(u.ID)
	if userID != "" {
		h.o.PublishUser(userID, realtime.ServerMessage{Type: realtime.MsgAccess, StreamerID: u.ID, Role: realtime.AccessRoleNone})
	}
	listChanged(h.o.PublishUser, u.ID)
	w.WriteHeader(http.StatusNoContent)
}

// Moderating handles GET /api/v1/moderating → dto.ModeratingList: the streamers the user
// moderates, each with its live auction and display settings (a failing lookup is logged
// and leaves that field at its default).
func (h *Handler) Moderating(w http.ResponseWriter, r *http.Request) {
	u, ok := h.user(w, r)
	if !ok {
		return
	}
	list, err := h.o.Store.Moderating(r.Context(), u.ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := dto.ModeratingList{Items: make([]dto.Moderating, 0, len(list))}
	for _, m := range list {
		item := toModerating(m)
		h.fillModerating(r, &item)
		out.Items = append(out.Items, item)
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// Leave handles DELETE /api/v1/moderating/{streamerId} → 204; the user's connections (other
// tabs) get access role none, the streamer's a moderators message.
func (h *Handler) Leave(w http.ResponseWriter, r *http.Request) {
	u, ok := h.user(w, r)
	if !ok {
		return
	}
	streamerID := r.PathValue("streamerId")
	if err := h.o.Store.Leave(r.Context(), u.ID, streamerID); err != nil {
		h.fail(w, r, err)
		return
	}
	h.o.Notifier.GrantsChanged(streamerID)
	h.o.PublishUser(u.ID, realtime.ServerMessage{Type: realtime.MsgAccess, StreamerID: streamerID, Role: realtime.AccessRoleNone})
	listChanged(h.o.PublishUser, streamerID)
	w.WriteHeader(http.StatusNoContent)
}
