package privacy

import (
	"context"
	"crypto/sha256"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	promdto "github.com/prometheus/client_model/go"

	"auc/backend/internal/platform/db/dbtest"
)

// Retention (m5-design §8.4, §12.2): rows just past each boundary go, rows just inside stay.
func TestRetention(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	id := func() string { return uuid.Must(uuid.NewV7()).String() }

	streamer, participant := id(), id()
	exec(`INSERT INTO users (id) VALUES ($1)`, streamer)
	exec(`INSERT INTO streamers (user_id, handle) VALUES ($1, 'retention_s')`, streamer)
	exec(`INSERT INTO participants (id, streamer_id, source, source_user_key, nickname) VALUES ($1, $2, 'twitch', '1', 'viewer')`, participant, streamer)

	text := func(expires string) string {
		bid := id()
		exec(`INSERT INTO bid_texts (bid_id, streamer_id, participant_id, message, received_at, expires_at)
			VALUES ($1, $2, $3, 'hello', `+expires+` - interval '12 months', `+expires+`)`, bid, streamer, participant)
		return bid
	}
	oldText, newText := text("now() - interval '1 second'"), text("now() + interval '1 minute'")

	report := func(status, resolved string) string {
		r := id()
		if status == "open" {
			exec(`INSERT INTO reports (id, streamer_id, target_kind, category, status) VALUES ($1, $2, 'page', 'other', 'open')`, r, streamer)
		} else {
			exec(`INSERT INTO reports (id, streamer_id, target_kind, category, status, resolution, resolved_at)
				VALUES ($1, $2, 'page', 'other', $3, 'dismiss', `+resolved+`)`, r, streamer, status)
		}
		return r
	}
	oldReport := report("dismissed", "now() - interval '12 months' - interval '1 minute'")
	oldActioned := report("actioned", "now() - interval '13 months'")
	newReport := report("dismissed", "now() - interval '12 months' + interval '1 minute'")
	openReport := report("open", "")

	hash := sha256.Sum256([]byte("token"))
	request := func(closed string) string {
		r := id()
		exec(`INSERT INTO privacy_requests (id, kind, status, status_token_hash, handles, nicknames, details, twitch_user_id, requester_user_id, closed_at)
			VALUES ($1, 'erasure', 'done', $2, '{retention_s}', '{viewer}', 'please', '1', $3, `+closed+`)`, r, hash[:], streamer)
		return r
	}
	oldRequest := request("now() - interval '30 days' - interval '1 minute'")
	newRequest := request("now() - interval '29 days'")
	openRequest := request("NULL")

	audit := func(at string) {
		exec(`INSERT INTO admin_audit (action, target_kind, at) VALUES ('user.view', 'user', ` + at + `)`)
	}
	audit("now() - interval '2 years' - interval '1 minute'")
	audit("now() - interval '2 years' + interval '1 minute'")

	m := NewRetentionMetrics()
	counts, err := RunRetention(ctx, pool, m)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{RetentionBidMessages: 1, RetentionReports: 2, RetentionPrivacyRequests: 1, RetentionAdminAudit: 1}
	for k, v := range want {
		if counts[k] != v {
			t.Errorf("%s: %d, want %d", k, counts[k], v)
		}
		if got := metricValue(t, m.deleted.WithLabelValues(k)); got != float64(v) {
			t.Errorf("metric %s = %v, want %d", k, got, v)
		}
	}
	if metricValue(t, m.lastSuccess) == 0 {
		t.Error("last success not set")
	}

	exists := func(q string, args ...any) bool {
		t.Helper()
		var ok bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (`+q+`)`, args...).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if exists(`SELECT 1 FROM bid_texts WHERE bid_id = $1`, oldText) || !exists(`SELECT 1 FROM bid_texts WHERE bid_id = $1`, newText) {
		t.Error("bid_texts boundary")
	}
	for r, keep := range map[string]bool{oldReport: false, oldActioned: false, newReport: true, openReport: true} {
		if exists(`SELECT 1 FROM reports WHERE id = $1`, r) != keep {
			t.Errorf("report %s: keep=%v", r, keep)
		}
	}
	redacted := func(r string) bool {
		return exists(`SELECT 1 FROM privacy_requests WHERE id = $1 AND redacted_at IS NOT NULL
			AND handles IS NULL AND nicknames IS NULL AND details IS NULL AND twitch_user_id IS NULL AND requester_user_id IS NULL`, r)
	}
	if !redacted(oldRequest) || redacted(newRequest) || redacted(openRequest) {
		t.Error("privacy request boundary")
	}
	if !exists(`SELECT 1 FROM privacy_requests WHERE id = $1`, oldRequest) {
		t.Error("a redacted request row must stay")
	}
	var audits int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM admin_audit`).Scan(&audits); err != nil || audits != 1 {
		t.Errorf("audit rows %d %v", audits, err)
	}

	// Idempotent: a second run touches nothing.
	counts, err = RunRetention(ctx, pool, m)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range counts {
		if v != 0 {
			t.Errorf("second run %s: %d", k, v)
		}
	}

	// The trigger still refuses anything younger than 2 years.
	if _, err := pool.Exec(ctx, `DELETE FROM admin_audit`); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Errorf("young audit delete: %v", err)
	}
}

// More rows than a batch: the loop runs until a batch is short.
func TestRetentionBatches(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO admin_audit (action, target_kind, at)
		SELECT 'user.view', 'user', now() - interval '3 years' FROM generate_series(1, $1)`, retentionBatch+7); err != nil {
		t.Fatal(err)
	}
	counts, err := RunRetention(ctx, pool, nil)
	if err != nil || counts[RetentionAdminAudit] != retentionBatch+7 {
		t.Fatalf("%v %v", counts, err)
	}
}

// metricValue reads a counter or gauge.
func metricValue(t *testing.T, c prometheus.Metric) float64 {
	t.Helper()
	var m promdto.Metric
	if err := c.Write(&m); err != nil {
		t.Fatal(err)
	}
	if m.Counter != nil {
		return m.Counter.GetValue()
	}
	return m.Gauge.GetValue()
}
