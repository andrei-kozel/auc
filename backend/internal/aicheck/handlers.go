package aicheck

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"auc/backend/internal/auth"
	"auc/backend/internal/catalog"
	"auc/backend/internal/enrich"
	"auc/backend/internal/features"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
)

// Handler serves /api/v1/ai/* behind auth.RequireUser.
type Handler struct {
	Logger  *slog.Logger
	Service *Service
	// CanReview reports whether userID is the streamer's moderator with Review AI.
	CanReview func(ctx context.Context, streamerID, userID string) (bool, error)
	// OnSettings runs after the streamer's settings changed.
	OnSettings func(streamerID string)
}

func (h *Handler) fail(w http.ResponseWriter, r *http.Request, op string, err error) {
	var (
		invalid  *InvalidError
		conflict *ConflictError
	)
	switch {
	case errors.As(err, &invalid):
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeInvalid, invalid.Msg)
	case errors.As(err, &conflict):
		seq := int64(conflict.Current)
		httpx.WriteJSON(w, http.StatusConflict, dto.ErrorBody{Code: dto.CodeConflict, Message: "changed elsewhere; reload", Seq: &seq})
	case errors.Is(err, ErrNoStreamer):
		httpx.WriteError(w, http.StatusForbidden, dto.CodeHandleRequired, "pick a handle first")
	case errors.Is(err, errNotReviewer):
		httpx.WriteError(w, http.StatusForbidden, dto.CodeForbidden, "not allowed")
	default:
		h.Logger.ErrorContext(r.Context(), "aicheck: "+op, "err", err, "request_id", httpx.RequestID(r.Context()))
		w.Header().Set("Retry-After", "1")
		httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "try again")
	}
}

func user(w http.ResponseWriter, r *http.Request) (string, bool) {
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, dto.CodeUnauthorized, "log in first")
	}
	return u.ID, ok
}

// Status is GET /api/v1/ai/status.
func (h *Handler) Status(w http.ResponseWriter, r *http.Request) {
	id, ok := user(w, r)
	if !ok {
		return
	}
	s, ctx := h.Service, r.Context()
	var out dto.AIStatus
	err := func() (err error) {
		if out.Available, err = s.available(ctx); err != nil || !out.Available {
			return err
		}
		if out.AutoRefund, err = s.opts.Switches.On(ctx, features.AIAutoRefund); err != nil {
			return err
		}
		ent, err := s.opts.Plans.For(ctx, id)
		if err != nil {
			return err
		}
		out.InPlan = ent.AI
		if !ent.AI {
			return nil
		}
		p := periodOf(ent, s.opts.Now())
		out.Total, out.ResetsAt = ent.AIChecks, p.resets
		out.Used, err = s.store.used(ctx, id, p)
		return err
	}()
	if err != nil {
		h.fail(w, r, "status", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func settingsDTO(s Settings) dto.AISettings {
	return dto.AISettings{Version: s.Version, On: s.On, AddFrom: s.Thresholds.AddFrom, RejectUpTo: s.Thresholds.RejectUpTo,
		MinAmount: s.MinAmount, AutoRefund: s.AutoRefund}
}

// GetSettings is GET /api/v1/ai/settings.
func (h *Handler) GetSettings(w http.ResponseWriter, r *http.Request) {
	id, ok := user(w, r)
	if !ok {
		return
	}
	s, err := h.Service.store.Settings(r.Context(), id)
	if err != nil {
		h.fail(w, r, "get settings", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, settingsDTO(s))
}

// PutSettings is PUT /api/v1/ai/settings, for the streamer only.
func (h *Handler) PutSettings(w http.ResponseWriter, r *http.Request) {
	id, ok := user(w, r)
	if !ok {
		return
	}
	var in dto.AISettings
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.WriteDecodeError(w, err)
		return
	}
	if in.On && !h.inPlan(w, r, id) {
		return
	}
	s, err := h.Service.store.PutSettings(r.Context(), id, Settings{Version: in.Version, On: in.On,
		Thresholds: enrich.Thresholds{AddFrom: in.AddFrom, RejectUpTo: in.RejectUpTo}, MinAmount: in.MinAmount, AutoRefund: in.AutoRefund})
	if err != nil {
		h.fail(w, r, "put settings", err)
		return
	}
	if h.OnSettings != nil {
		h.OnSettings(id)
	}
	httpx.WriteJSON(w, http.StatusOK, settingsDTO(s))
}

// inPlan answers 403 plan_required when the streamer's plan has no AI checks.
func (h *Handler) inPlan(w http.ResponseWriter, r *http.Request, streamerID string) bool {
	ent, err := h.Service.opts.Plans.For(r.Context(), streamerID)
	if err != nil {
		h.fail(w, r, "plan", err)
		return false
	}
	if !ent.AI {
		httpx.WriteError(w, http.StatusForbidden, dto.CodePlanRequired, "AI checks need Pro")
	}
	return ent.AI
}

// rulesOf returns whose rules of which type the request is about; it answers for itself when
// the user may not touch them.
func (h *Handler) rulesOf(w http.ResponseWriter, r *http.Request) (streamerID string, kind catalog.Kind, ok bool) {
	id, ok := user(w, r)
	if !ok {
		return "", "", false
	}
	if kind = catalog.Kind(r.PathValue("kind")); !kind.Valid() {
		httpx.WriteError(w, http.StatusNotFound, dto.CodeNotFound, "unknown type")
		return "", "", false
	}
	streamerID = r.URL.Query().Get("streamer")
	if streamerID == "" || streamerID == id {
		return id, kind, true
	}
	may, err := h.CanReview(r.Context(), streamerID, id)
	if err == nil && !may {
		err = errNotReviewer
	}
	if err != nil {
		h.fail(w, r, "rules", err)
		return "", "", false
	}
	return streamerID, kind, true
}

func rulesDTO(kind catalog.Kind, s RuleSet) dto.AIRules {
	out := dto.AIRules{Kind: string(kind), Version: s.Version, Hash: s.Hash, Rules: make([]dto.AIRule, len(s.Rules))}
	for i, r := range s.Rules {
		out.Rules[i] = dto.AIRule(r)
	}
	return out
}

// GetRules is GET /api/v1/ai/rules/{kind}[?streamer=].
func (h *Handler) GetRules(w http.ResponseWriter, r *http.Request) {
	streamerID, kind, ok := h.rulesOf(w, r)
	if !ok {
		return
	}
	s, err := h.Service.store.Rules(r.Context(), streamerID, kind)
	if err != nil {
		h.fail(w, r, "get rules", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, rulesDTO(kind, s))
}

// PutRules is PUT /api/v1/ai/rules/{kind}[?streamer=].
func (h *Handler) PutRules(w http.ResponseWriter, r *http.Request) {
	streamerID, kind, ok := h.rulesOf(w, r)
	if !ok {
		return
	}
	var in dto.AIRules
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.WriteDecodeError(w, err)
		return
	}
	if !h.inPlan(w, r, streamerID) {
		return
	}
	rules := make([]enrich.Rule, len(in.Rules))
	for i, x := range in.Rules {
		rules[i] = enrich.Rule(x)
	}
	s, err := h.Service.store.PutRules(r.Context(), streamerID, kind, RuleSet{Version: in.Version, Rules: rules})
	if err != nil {
		h.fail(w, r, "put rules", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, rulesDTO(kind, s))
}
