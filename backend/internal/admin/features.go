package admin

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"auc/backend/internal/admin/audit"
	"auc/backend/internal/auth"
	"auc/backend/internal/catalog"
	"auc/backend/internal/features"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
)

// FeatureOptions are what the Features page shows and changes.
type FeatureOptions struct {
	Switches *features.Store
	Imports  *catalog.Control
	// SpentToday is what AI checks cost today (UTC), in millionths of a US dollar.
	SpentToday     func(ctx context.Context, now time.Time) (int64, error)
	DailyCapMicros int64
	Providers      []string // AI providers with a key, the first asked first
	// Changed runs after a switch changed.
	Changed func(name string)
}

// Features is GET /admin/api/features.
func (h *Handlers) Features(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	out := dto.AdminFeatures{Features: []dto.AdminFeature{}, Providers: append([]string{}, h.features.Providers...),
		DailyCapMicros: h.features.DailyCapMicros, Imports: []dto.AdminImport{}}
	list, err := h.features.Switches.List(ctx)
	if err != nil {
		h.fail(w, r, "features", err)
		return
	}
	for _, f := range list {
		d := dto.AdminFeature{Name: f.Name, On: f.On, ChangedAt: f.ChangedAt}
		if f.ChangedBy != "" {
			if d.ChangedBy, err = auth.DisplayName(ctx, h.pool, f.ChangedBy); err != nil {
				h.fail(w, r, "features", err)
				return
			}
		}
		out.Features = append(out.Features, d)
	}
	if out.SpentTodayMicros, err = h.features.SpentToday(ctx, h.now()); err != nil {
		h.fail(w, r, "features", err)
		return
	}
	imports, err := h.features.Imports.Status(ctx)
	if err != nil {
		h.fail(w, r, "features", err)
		return
	}
	for _, i := range imports {
		out.Imports = append(out.Imports, dto.AdminImport(i))
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// SetFeature is PUT /admin/api/features/{name}, audited as feature.set.
func (h *Handlers) SetFeature(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req dto.AdminFeatureChange
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteDecodeError(w, err)
		return
	}
	changed, err := SetSwitch(r.Context(), h.inTx, name, req.On, adminID(r))
	if errors.Is(err, features.ErrUnknown) {
		notFound(w)
		return
	}
	if err != nil {
		h.fail(w, r, "set a feature", err)
		return
	}
	if changed {
		h.features.Switches.Forget()
		if h.features.Changed != nil {
			h.features.Changed(name)
		}
	}
	h.Features(w, r)
}

// SetSwitch changes a switch with its audit row; adminID "" is the server CLI.
func SetSwitch(ctx context.Context, inTx func(context.Context, func(pgx.Tx) error) error, name string, on bool, adminID string) (changed bool, err error) {
	err = inTx(ctx, func(tx pgx.Tx) error {
		if changed, err = features.Set(ctx, tx, name, on, adminID); err != nil || !changed {
			return err
		}
		return audit.Write(ctx, tx, audit.Entry{AdminID: adminID, Action: audit.FeatureSet, TargetKind: audit.TargetFeature,
			TargetID: name, Summary: map[string]any{"on": on}})
	})
	return changed && err == nil, err
}

// StartImport is POST /admin/api/imports/{source}/start, audited as import.start.
func (h *Handlers) StartImport(w http.ResponseWriter, r *http.Request) {
	h.changeImport(w, r, audit.ImportStart, h.features.Imports.Start)
}

// StopImport is POST /admin/api/imports/{source}/stop, audited as import.stop.
func (h *Handlers) StopImport(w http.ResponseWriter, r *http.Request) {
	h.changeImport(w, r, audit.ImportStop, h.features.Imports.Stop)
}

func (h *Handlers) changeImport(w http.ResponseWriter, r *http.Request, action string, change func(context.Context, pgx.Tx, string) error) {
	ctx, source := r.Context(), r.PathValue("source")
	err := h.inTx(ctx, func(tx pgx.Tx) error {
		if err := change(ctx, tx, source); err != nil {
			return err
		}
		return audit.Write(ctx, tx, audit.Entry{AdminID: adminID(r), Action: action, TargetKind: audit.TargetImport, TargetID: source})
	})
	switch {
	case errors.Is(err, catalog.ErrUnknownSource):
		notFound(w)
	case errors.Is(err, catalog.ErrNoContact), errors.Is(err, catalog.ErrNoSteamKey):
		httpx.WriteError(w, http.StatusConflict, dto.CodeConflict, "a setting of this source is missing")
	case err != nil:
		h.fail(w, r, action, err)
	default:
		h.Features(w, r)
	}
}
