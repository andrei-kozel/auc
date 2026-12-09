package cdn

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/platform/db/dbtest"
)

func queued(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT tag FROM cdn_purges ORDER BY tag`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func TestQueueCoalescesAndChecksTags(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	if err := Queue(ctx, pool, StreamerTag("a_b_c"), StreamerTag("a_b_c"), TagHTML); err != nil {
		t.Fatal(err)
	}
	if err := Queue(ctx, pool, StreamerTag("a_b_c")); err != nil {
		t.Fatal(err)
	}
	if got := queued(t, pool); !slices.Equal(got, []string{"html", "s:a_b_c"}) {
		t.Fatalf("queued = %v", got)
	}
	if err := Queue(ctx, pool, ""); err == nil {
		t.Error("empty tag accepted")
	}
	if err := Queue(ctx, pool, string(make([]byte, 65))); err == nil {
		t.Error("65-byte tag accepted")
	}

	user := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id) VALUES ($1); `, user); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO streamers (user_id, handle) VALUES ($1, 'tag_owner')`, user); err != nil {
		t.Fatal(err)
	}
	if err := QueueStreamer(ctx, pool, user, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	if got := queued(t, pool); !slices.Equal(got, []string{"html", "s:a_b_c", "s:tag_owner"}) {
		t.Fatalf("queued after QueueStreamer = %v", got)
	}
}

// fakeCloudflare records purge calls and fails while fail is set.
type fakeCloudflare struct {
	mu    sync.Mutex
	calls [][]string
	auth  []string
	paths []string
	fail  bool
}

func (f *fakeCloudflare) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var body struct {
		Tags []string `json:"tags"`
	}
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &body)
	f.calls = append(f.calls, body.Tags)
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	f.paths = append(f.paths, r.Method+" "+r.URL.Path)
	if f.fail {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"success":false,"errors":[{"code":1015,"message":"rate limited"}]}`)
		return
	}
	_, _ = io.WriteString(w, `{"success":true,"errors":[],"result":{"id":"x"}}`)
}

// TestPurgeJob: ≤ 100 tags per call, oldest first; a failed call keeps the rows; without a
// purger the rows are only deleted (V3, m5-design §12.2).
func TestPurgeJob(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	for i := range 150 {
		if _, err := pool.Exec(ctx, `INSERT INTO cdn_purges (tag, queued_at) VALUES ($1, now() - make_interval(secs => $2))`,
			fmt.Sprintf("s:h%03d", i), 1000-i); err != nil {
			t.Fatal(err)
		}
	}
	cf := &fakeCloudflare{fail: true}
	srv := httptest.NewServer(cf)
	defer srv.Close()
	m := NewMetrics()
	job := &Job{Pool: pool, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Metrics: m,
		Purger: &Cloudflare{APIBase: srv.URL, Token: "tok", ZoneID: "zone-1"}}

	if _, err := job.RunOnce(ctx); err == nil {
		t.Fatal("failed purge returned no error")
	}
	if n := len(queued(t, pool)); n != 150 {
		t.Fatalf("after a failed purge %d tags queued, want 150", n)
	}

	cf.mu.Lock()
	cf.fail = false
	cf.mu.Unlock()
	sent, err := job.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(sent) != 100 || !slices.Contains(sent, "s:h000") || slices.Contains(sent, "s:h100") {
		t.Fatalf("first batch: %d tags, oldest first expected", len(sent))
	}
	sent, err = job.RunOnce(ctx)
	if err != nil || len(sent) != 50 {
		t.Fatalf("second batch: %d tags, err %v", len(sent), err)
	}
	if sent, err := job.RunOnce(ctx); err != nil || len(sent) != 0 {
		t.Fatalf("empty queue: %v %v", sent, err)
	}
	cf.mu.Lock()
	defer cf.mu.Unlock()
	if len(cf.calls) != 3 { // the failed one and two batches; an empty queue sends nothing
		t.Fatalf("calls = %d", len(cf.calls))
	}
	for i, c := range cf.calls {
		if len(c) > MaxTagsPerRequest || cf.auth[i] != "Bearer tok" || cf.paths[i] != "POST /zones/zone-1/purge_cache" {
			t.Errorf("call %d: %d tags, %q, %q", i, len(c), cf.auth[i], cf.paths[i])
		}
	}

	// Without Cloudflare the rows are deleted and nothing is sent.
	if err := Queue(ctx, pool, "s:dev_only"); err != nil {
		t.Fatal(err)
	}
	job.Purger = nil
	if sent, err := job.RunOnce(ctx); err != nil || !slices.Equal(sent, []string{"s:dev_only"}) {
		t.Fatalf("dev run: %v %v", sent, err)
	}
	if got := queued(t, pool); len(got) != 0 {
		t.Fatalf("dev run left %v", got)
	}
}

func TestCloudflareRefusesTooManyTags(t *testing.T) {
	c := &Cloudflare{APIBase: "http://127.0.0.1:1", Token: "t", ZoneID: "z"}
	if err := c.PurgeTags(context.Background(), make([]string, 101)); err == nil {
		t.Fatal("101 tags accepted")
	}
	if err := c.PurgeTags(context.Background(), nil); err != nil {
		t.Fatalf("no tags: %v", err)
	}
}
