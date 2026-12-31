package admin

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"auc/backend/internal/admin/audit"
	"auc/backend/internal/auth"
	"auc/backend/internal/cdn"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db"
	"auc/backend/internal/platform/httpx"
)

// Engine is the auction engine's blocking surface (m5-design §7.5):
// Block stops the streamer's actors after their snapshot and makes later use fail with
// ErrBlocked; Unblock lifts it.
type Engine interface {
	Block(ctx context.Context, streamerID string) error
	Unblock(streamerID string)
}

// Listening switches a streamer's integration listening and enqueues its apply job
// (integrations.Service.SetListening).
type Listening interface {
	SetListening(ctx context.Context, streamerID string, listening bool) error
}

// BlockEffects are what a block or unblock does after its transaction commits. Nil fields
// are skipped.
type BlockEffects struct {
	Engine     Engine
	Listening  Listening
	ForgetUser func(userID string) // auth.Sessions.ForgetUser
	CloseUser  func(userID string) // hub.CloseUser(userID, 4401)
	// PageChange drops this process's cached resolution of the streamer's public page.
	PageChange func(streamerID string)
}

var (
	errAlreadyBlocked = errors.New("admin: already blocked")
	errNotBlocked     = errors.New("admin: not blocked")
	errSelf           = errors.New("admin: own account")
)

// blockResult says what the block touched, for its after-commit effects and the audit row.
type blockResult struct {
	Streamer   bool `json:"streamer"`
	Sessions   int  `json:"sessions"`
	Connection bool `json:"connection"`
}

// blockTx blocks userID in tx (§7.5): the user row, every session, listening off and a purge
// for a streamer. The caller writes the audit row.
func blockTx(ctx context.Context, tx pgx.Tx, userID, reason, adminID string) (blockResult, error) {
	var res blockResult
	if userID == adminID {
		return res, errSelf
	}
	var blocked bool
	err := tx.QueryRow(ctx, `SELECT blocked_at IS NOT NULL, EXISTS (SELECT 1 FROM streamers WHERE user_id = $1)
		FROM users WHERE id = $1 FOR UPDATE`, userID).Scan(&blocked, &res.Streamer)
	switch {
	case db.IsNoRows(err):
		return res, errNotFound
	case err != nil:
		return res, err
	case blocked:
		return res, errAlreadyBlocked
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET blocked_at = now(), blocked_reason = $2 WHERE id = $1`, userID, reason); err != nil {
		return res, err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, userID)
	if err != nil {
		return res, err
	}
	res.Sessions = int(tag.RowsAffected())
	if res.Streamer {
		tag, err := tx.Exec(ctx, `UPDATE integration_connections SET listening = false, updated_at = now() WHERE streamer_id = $1`, userID)
		if err != nil {
			return res, err
		}
		res.Connection = tag.RowsAffected() > 0
		if err := cdn.QueueStreamer(ctx, tx, userID); err != nil {
			return res, err
		}
	}
	return res, nil
}

// afterBlock runs the effects of a committed block. Failures are logged: the block itself
// holds (sessions are gone and the lookup refuses blocked users).
func (h *Handlers) afterBlock(ctx context.Context, userID string, res blockResult) {
	e := h.effects
	if e.ForgetUser != nil {
		e.ForgetUser(userID)
	}
	if e.CloseUser != nil {
		e.CloseUser(userID)
	}
	if !res.Streamer {
		return
	}
	if e.PageChange != nil {
		e.PageChange(userID)
	}
	if e.Engine != nil {
		if err := e.Engine.Block(ctx, userID); err != nil {
			h.logger.ErrorContext(ctx, "admin: engine block", "user_id", userID, "err", err)
		}
	}
	if res.Connection && e.Listening != nil {
		if err := e.Listening.SetListening(ctx, userID, false); err != nil {
			h.logger.ErrorContext(ctx, "admin: listening off", "user_id", userID, "err", err)
		}
	}
}

func (h *Handlers) blockError(w http.ResponseWriter, r *http.Request, what string, err error) {
	switch {
	case errors.Is(err, errNotFound):
		notFound(w)
	case errors.Is(err, errAlreadyBlocked):
		httpx.WriteError(w, http.StatusConflict, dto.CodeConflict, "the user is blocked already")
	case errors.Is(err, errNotBlocked):
		httpx.WriteError(w, http.StatusConflict, dto.CodeConflict, "the user is not blocked")
	case errors.Is(err, errSelf):
		httpx.WriteError(w, http.StatusConflict, dto.CodeConflict, "you cannot block your own account")
	default:
		h.fail(w, r, what, err)
	}
}

// Block is POST /admin/api/users/{id}/block (re-login; 204), audited as user.block.
func (h *Handlers) Block(w http.ResponseWriter, r *http.Request) {
	userID := r.PathValue("id")
	if uuid.Validate(userID) != nil {
		notFound(w)
		return
	}
	if !auth.RequireFreshAdmin(w, r, h.now()) {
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
	var res blockResult
	err := h.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		if res, err = blockTx(ctx, tx, userID, reason, adminID(r)); err != nil {
			return err
		}
		return audit.Write(ctx, tx, audit.Entry{AdminID: adminID(r), Action: audit.UserBlock, TargetKind: audit.TargetUser,
			TargetID: userID, Reason: reason, Summary: res})
	})
	if err != nil {
		h.blockError(w, r, "block", err)
		return
	}
	h.afterBlock(context.WithoutCancel(ctx), userID, res)
	w.WriteHeader(http.StatusNoContent)
}

// Unblock is POST /admin/api/users/{id}/unblock (re-login; 204), audited as user.unblock.
// Listening stays off until the streamer turns it on.
func (h *Handlers) Unblock(w http.ResponseWriter, r *http.Request) {
	userID := r.PathValue("id")
	if uuid.Validate(userID) != nil {
		notFound(w)
		return
	}
	if !auth.RequireFreshAdmin(w, r, h.now()) {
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
	var streamer bool
	err := h.inTx(ctx, func(tx pgx.Tx) error {
		var blocked bool
		err := tx.QueryRow(ctx, `SELECT blocked_at IS NOT NULL, EXISTS (SELECT 1 FROM streamers WHERE user_id = $1)
			FROM users WHERE id = $1 FOR UPDATE`, userID).Scan(&blocked, &streamer)
		switch {
		case db.IsNoRows(err):
			return errNotFound
		case err != nil:
			return err
		case !blocked:
			return errNotBlocked
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET blocked_at = NULL, blocked_reason = NULL WHERE id = $1`, userID); err != nil {
			return err
		}
		if streamer {
			if err := cdn.QueueStreamer(ctx, tx, userID); err != nil {
				return err
			}
		}
		return audit.Write(ctx, tx, audit.Entry{AdminID: adminID(r), Action: audit.UserUnblock, TargetKind: audit.TargetUser,
			TargetID: userID, Reason: reason, Summary: map[string]bool{"streamer": streamer}})
	})
	if err != nil {
		h.blockError(w, r, "unblock", err)
		return
	}
	if streamer && h.effects.Engine != nil {
		h.effects.Engine.Unblock(userID)
	}
	if streamer && h.effects.PageChange != nil {
		h.effects.PageChange(userID)
	}
	w.WriteHeader(http.StatusNoContent)
}
