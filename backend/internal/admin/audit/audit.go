// Package audit writes admin_audit rows (docs/architecture/m5-design.md §7, V6): every admin
// write, and every admin read of personal data, commits in the same transaction as its row.
// The table is append-only for the application (a trigger); the retention job deletes rows
// older than 2 years. Summaries never hold messages or nicknames.
package audit

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Actions (admin_audit.action).
const (
	AdminGrant        = "admin.grant"
	AdminRevoke       = "admin.revoke"
	UserSearch        = "user.search"
	UserView          = "user.view"
	UserBlock         = "user.block"
	UserUnblock       = "user.unblock"
	PlanGrant         = "plan.grant"
	PlanTrial         = "plan.trial"
	PlanRevoke        = "plan.revoke"
	ReportList        = "report.list"
	ReportView        = "report.view"
	ReportReveal      = "report.reveal"
	ReportResolve     = "report.resolve"
	ParticipantSearch = "participant.search"
	PrivacyView       = "privacy.view"
	PrivacyExecute    = "privacy.execute"
	PrivacyReject     = "privacy.reject"
	PrivacyExport     = "privacy.export"
	AuditView         = "audit.view"
	FeatureSet        = "feature.set"
	ImportStart       = "import.start"
	ImportStop        = "import.stop"
)

// Target kinds (admin_audit.target_kind).
const (
	TargetUser           = "user"
	TargetReport         = "report"
	TargetPrivacyRequest = "privacy_request"
	TargetPlanOverride   = "plan_override"
	TargetAudit          = "audit"
	TargetParticipant    = "participant"
	TargetFeature        = "feature"
	TargetImport         = "import"
)

// Execer is a transaction (or, for tests, anything that can Exec).
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

var _ Execer = pgx.Tx(nil)

// Entry is one audit row. AdminID "" is the server CLI. Summary is marshalled to JSON (nil
// = {}).
type Entry struct {
	AdminID    string
	Action     string
	TargetKind string
	TargetID   string
	Reason     string
	Summary    any
}

// MaxTargetID bounds target_id so it stays well below PostgreSQL's 2,704-byte B-tree
// index row limit on admin_audit_target_idx. Multi-target batch actions store their complete
// ID list in Summary JSONB.
const MaxTargetID = 1000

// JoinTargetIDs joins ids with commas up to MaxTargetID without splitting an ID in half.
func JoinTargetIDs(ids []string) string {
	var out []byte
	for i, id := range ids {
		need := len(id)
		if i > 0 {
			need++
		}
		if len(out)+need > MaxTargetID {
			break
		}
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, id...)
	}
	return string(out)
}

// Write inserts e in q's transaction.
func Write(ctx context.Context, q Execer, e Entry) error {
	summary := []byte("{}")
	if e.Summary != nil {
		b, err := json.Marshal(e.Summary)
		if err != nil {
			return fmt.Errorf("audit: summary: %w", err)
		}
		summary = b
	}
	var admin *string
	if e.AdminID != "" {
		admin = &e.AdminID
	}
	target := e.TargetID
	if len(target) > MaxTargetID {
		target = target[:MaxTargetID]
	}
	if _, err := q.Exec(ctx, `INSERT INTO admin_audit (admin_id, action, target_kind, target_id, reason, summary)
		VALUES ($1, $2, $3, $4, $5, $6)`, admin, e.Action, e.TargetKind, target, e.Reason, summary); err != nil {
		return fmt.Errorf("audit: write %s: %w", e.Action, err)
	}
	return nil
}
