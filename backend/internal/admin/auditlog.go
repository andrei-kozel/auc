package admin

import (
	"net/http"
	"strconv"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"auc/backend/internal/admin/audit"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
)

const auditPage = 100

// Audit is GET /admin/api/audit?admin=&targetKind=&targetId=&cursor=: newest first, ≤ 100
// rows, keyset by id (the cursor is the last id). Reading it is audited as audit.view.
func (h *Handlers) Audit(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var adminFilter, kind, target *string
	if v := q.Get("admin"); v != "" {
		if uuid.Validate(v) != nil {
			invalid(w, "admin must be a user id")
			return
		}
		adminFilter = &v
	}
	if v := q.Get("targetKind"); v != "" {
		if len(v) > 32 {
			invalid(w, "targetKind is too long")
			return
		}
		kind = &v
	}
	if v := q.Get("targetId"); v != "" {
		if !utf8.ValidString(v) || len(v) > audit.MaxTargetID {
			invalid(w, "targetId is too long")
			return
		}
		target = &v
	}
	var before *int64
	if v := q.Get("cursor"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			invalid(w, "bad cursor")
			return
		}
		before = &n
	}
	ctx := r.Context()
	out := dto.AuditList{Items: []dto.AuditRow{}}
	err := h.inTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, COALESCE(admin_id::text, ''), action, target_kind, target_id, reason, summary, at
			FROM admin_audit
			WHERE ($1::uuid IS NULL OR admin_id = $1) AND ($2::text IS NULL OR target_kind = $2)
			  AND ($3::text IS NULL OR target_id = $3
			       OR summary->'reportIds' @> to_jsonb($3::text)
			       OR summary->'participantIds' @> to_jsonb($3::text)
			       OR summary->'requestIds' @> to_jsonb($3::text)
			       OR summary->'userIds' @> to_jsonb($3::text))
			  AND ($4::bigint IS NULL OR id < $4)
			ORDER BY id DESC LIMIT $5`, adminFilter, kind, target, before, auditPage+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a dto.AuditRow
			var summary []byte
			if err := rows.Scan(&a.ID, &a.AdminID, &a.Action, &a.TargetKind, &a.TargetID, &a.Reason, &summary, &a.At); err != nil {
				return err
			}
			a.Summary = summary
			out.Items = append(out.Items, a)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(out.Items) > auditPage {
			out.Items = out.Items[:auditPage]
			out.NextCursor = strconv.FormatInt(out.Items[auditPage-1].ID, 10)
		}
		return audit.Write(ctx, tx, audit.Entry{AdminID: adminID(r), Action: audit.AuditView, TargetKind: audit.TargetAudit,
			Summary: map[string]any{"admin": adminFilter, "targetKind": kind, "targetId": target, "rows": len(out.Items)}})
	})
	if err != nil {
		h.fail(w, r, "audit view", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}
