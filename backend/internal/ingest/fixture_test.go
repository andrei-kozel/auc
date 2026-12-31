package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	clientmodel "github.com/prometheus/client_model/go"
	"github.com/riverqueue/river"

	"auc/backend/internal/auction"
	"auc/backend/internal/auth"
	"auc/backend/internal/engine"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/integrations"
	"auc/backend/internal/jobs"
	"auc/backend/internal/platform/db"
	"auc/backend/internal/platform/db/dbtest"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/twitch"
	"auc/backend/internal/twitch/eventsub"
	"auc/backend/internal/wheel"
)

const (
	testSecret  = "test-eventsub-secret-1"
	testSecret2 = "test-eventsub-secret-2"
	broadcaster = "b-1000"
	ourReward   = "reward-ours"
)

// fakeDirectory knows connections by broadcaster and our reward ids.
type fakeDirectory struct {
	mu      sync.Mutex
	conns   map[string]integrations.Connection
	rewards map[string]bool
	err     error
}

func (d *fakeDirectory) ByBroadcaster(_ context.Context, id string) (integrations.Connection, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return integrations.Connection{}, false, d.err
	}
	c, ok := d.conns[id]
	return c, ok, nil
}

func (d *fakeDirectory) OwnsReward(_ context.Context, _, rewardID string) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.rewards[rewardID], nil
}

// fakeEvents records the connection events.
type fakeEvents struct {
	mu       sync.Mutex
	verified []string
	revoked  []string
	calls    []string
	// verifiedUnbounded counts Verified calls without a deadline (M3 review L10).
	verifiedUnbounded int
}

func (e *fakeEvents) Verified(ctx context.Context, id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.verified = append(e.verified, id)
	if _, ok := ctx.Deadline(); !ok {
		e.verifiedUnbounded++
	}
	return nil
}
func (e *fakeEvents) Revoked(_ context.Context, s eventsub.Subscription) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.revoked = append(e.revoked, s.Status)
	return nil
}
func (e *fakeEvents) RewardUpdated(context.Context, eventsub.RewardEvent) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, "update")
	return nil
}
func (e *fakeEvents) RewardRemoved(context.Context, eventsub.RewardEvent) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, "remove")
	return nil
}
func (e *fakeEvents) AuthorizationRevoked(context.Context, eventsub.RevokeEvent) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, "authrevoke")
	return nil
}

// fakeEngine answers Deliver with a fixed outcome and records calls.
type fakeEngine struct {
	pool      *pgxpool.Pool
	mu        sync.Mutex
	outcome   engine.DeliverOutcome
	err       error
	delivered []auction.IncomingBid
	submits   []string // "user|auction|n ids"
	integ     []string
	integErr  error
	// skipped makes SubmitCommand commit with these ids skipped (RedemptionsSkippedError).
	skipped []dto.RedemptionSkip
	// failSubmitAt makes the n-th and later SubmitCommand calls fail (0: never).
	failSubmitAt int
	groups       map[string]auction.SettleFlags
	winner       *auction.Winner
	// deliverHook runs first in Deliver (outside mu); an error is Deliver's answer.
	deliverHook func(ctx context.Context, in auction.IncomingBid) error
}

func (f *fakeEngine) Deliver(ctx context.Context, _, _ string, in auction.IncomingBid) (engine.DeliverResult, error) {
	f.mu.Lock()
	hook := f.deliverHook
	f.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, in); err != nil {
			return engine.DeliverResult{}, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return engine.DeliverResult{}, f.err
	}
	f.delivered = append(f.delivered, in)
	return engine.DeliverResult{Outcome: f.outcome}, nil
}

func (f *fakeEngine) SubmitCommand(_ context.Context, userID, auctionID, _ string, _ auction.Command) (dto.CommandResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.submits = append(f.submits, userID+"|"+auctionID)
	if f.failSubmitAt > 0 && len(f.submits) >= f.failSubmitAt {
		return dto.CommandResult{}, engine.ErrBusy
	}
	if f.skipped != nil {
		return dto.CommandResult{Seq: 2}, &engine.RedemptionsSkippedError{Skipped: f.skipped}
	}
	return dto.CommandResult{}, f.err
}

func (f *fakeEngine) SubmitIntegration(_ context.Context, _, connectionID string, _ auction.Command) (dto.CommandResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.integ = append(f.integ, connectionID)
	if f.integErr != nil {
		return dto.CommandResult{}, f.integErr
	}
	return dto.CommandResult{}, f.err
}

// SettleAccess admits only the auction's streamer (moderators: the app's e2e test).
func (f *fakeEngine) SettleAccess(ctx context.Context, userID, auctionID string) (engine.SettleAccess, error) {
	var streamer, status string
	err := f.pool.QueryRow(ctx, `SELECT streamer_id::text, status FROM auctions WHERE id::text = $1`, auctionID).Scan(&streamer, &status)
	if db.IsNoRows(err) || err == nil && streamer != userID {
		return engine.SettleAccess{}, engine.ErrNotFound
	}
	return engine.SettleAccess{StreamerID: streamer, Ended: status == "ended", ViewAmounts: true}, err
}

func (f *fakeEngine) RedemptionGroups(context.Context, string, string) (map[string]auction.SettleFlags, *auction.Winner, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.groups, f.winner, nil
}

// fixture is a streamer with a Twitch connection, an ingest Service on an insert-only River
// client (jobs are inspected, not run) and the webhook.
type fixture struct {
	t        *testing.T
	ctx      context.Context
	pool     *pgxpool.Pool
	streamer string
	connID   string
	dir      *fakeDirectory
	events   *fakeEvents
	eng      *fakeEngine
	twitch   *fakeTwitch
	svc      *Service
	hook     *Webhook
	server   http.Handler
	now      atomic.Pointer[time.Time]
	changes  atomic.Int64
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool := dbtest.New(t)
	return newFixtureOn(t, pool)
}

func newFixtureOn(t *testing.T, pool *pgxpool.Pool) *fixture {
	t.Helper()
	f := &fixture{t: t, ctx: context.Background(), pool: pool}
	f.streamer = f.addStreamer()
	f.connID = f.addConnection(f.streamer, broadcaster)
	f.dir = &fakeDirectory{
		conns:   map[string]integrations.Connection{broadcaster: {ID: f.connID, StreamerID: f.streamer, BroadcasterID: broadcaster, Status: "active", Listening: true}},
		rewards: map[string]bool{ourReward: true, "reward-2": true},
	}
	f.events = &fakeEvents{}
	f.eng = &fakeEngine{pool: pool, outcome: engine.DeliverDelivered}
	f.twitch = newFakeTwitch()
	now := time.Now()
	f.now.Store(&now)
	svc, err := New(Options{Pool: pool, Logger: slog.New(slog.DiscardHandler), Directory: f.dir, Twitch: f.twitch,
		OnRedemptions: func(string) { f.changes.Add(1) }})
	if err != nil {
		t.Fatal(err)
	}
	c, err := jobs.NewInsertClient(pool, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	svc.SetJobs(c)
	svc.SetEngine(f.eng)
	f.svc = svc
	f.hook = NewWebhook(WebhookOptions{Logger: slog.New(slog.DiscardHandler), Secrets: []string{testSecret, testSecret2},
		Ingest: svc, Events: f.events, Now: func() time.Time { return *f.now.Load() }})
	f.server = wrapServer(f.hook)
	return f
}

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

func (f *fixture) addStreamer() string {
	id := uuid.Must(uuid.NewV7()).String()
	f.exec(`INSERT INTO users (id) VALUES ($1)`, id)
	f.exec(`INSERT INTO streamers (user_id, handle) VALUES ($1, $2)`, id, "s"+strings.ReplaceAll(id, "-", "")[:20])
	return id
}

func (f *fixture) addConnection(streamer, broadcasterID string) string {
	id := uuid.Must(uuid.NewV7()).String()
	// Tokens are opaque here (the fake Twitch client never reads them); a connection with
	// tokens is one the apply job can serve.
	f.exec(`INSERT INTO integration_connections (id, streamer_id, provider, provider_user_id, provider_login, status, config, access_token, refresh_token)
		VALUES ($1, $2, 'twitch', $3, 'chan', 'active', '{}', '\x01', '\x01')`, id, streamer, broadcasterID)
	return id
}

// addAuction inserts a live (ended=false) or ended auction of the fixture's streamer.
func (f *fixture) addAuction(ended bool) string {
	id := uuid.Must(uuid.NewV7()).String()
	if ended {
		f.exec(`INSERT INTO auctions (id, streamer_id, name, type, created_at, status, ended_at, end_method, final_seq)
			VALUES ($1, $2, 'Ended', 'games', now(), 'ended', now(), 'none', 1)`, id, f.streamer)
	} else {
		f.exec(`INSERT INTO auctions (id, streamer_id, name, type, created_at) VALUES ($1, $2, 'Live', 'games', now())`, id, f.streamer)
	}
	return id
}

// redemption is a redemption.add event body.
func redemption(id, user, input string, cost int64, reward string) eventsub.RedemptionEvent {
	return eventsub.RedemptionEvent{
		ID: id, BroadcasterUserID: broadcaster, BroadcasterUserLogin: "chan", BroadcasterUserName: "Chan",
		UserID: "u-" + user, UserLogin: strings.ToLower(user), UserName: user, UserInput: input,
		Status: eventsub.RedemptionUnfulfilled, Reward: eventsub.RewardRef{ID: reward, Title: "Auction", Cost: cost},
		RedeemedAt: time.Now().UTC().Truncate(time.Microsecond),
	}
}

// body builds an EventSub notification body.
func body(t *testing.T, subType string, event any) []byte {
	t.Helper()
	ev, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]any{
		"subscription": eventsub.Subscription{ID: "sub-1", Status: "enabled", Type: subType, Version: "1",
			Condition: eventsub.Condition{BroadcasterUserID: broadcaster}, Transport: eventsub.Transport{Method: "webhook"}},
		"event": json.RawMessage(ev),
	}
	b, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type req struct {
	msgID, msgType, secret string
	at                     time.Time
	ip                     string
	skipHeaders            bool
}

// send posts a signed webhook and returns the response.
func (f *fixture) send(b []byte, r req) *httptest.ResponseRecorder {
	return sendTo(f.server, b, r, *f.now.Load())
}

func sendTo(h http.Handler, b []byte, r req, now time.Time) *httptest.ResponseRecorder {
	if r.msgID == "" {
		r.msgID = uuid.NewString()
	}
	if r.msgType == "" {
		r.msgType = eventsub.MessageNotification
	}
	if r.secret == "" {
		r.secret = testSecret
	}
	if r.at.IsZero() {
		r.at = now
	}
	if r.ip == "" {
		r.ip = "198.51.100.7"
	}
	hr := httptest.NewRequest("POST", "/webhooks/twitch", strings.NewReader(string(b)))
	hr.RemoteAddr = r.ip + ":443"
	ts := r.at.UTC().Format(time.RFC3339Nano)
	if !r.skipHeaders {
		hr.Header.Set(eventsub.HeaderMessageID, r.msgID)
		hr.Header.Set(eventsub.HeaderMessageTimestamp, ts)
		hr.Header.Set(eventsub.HeaderMessageType, r.msgType)
		hr.Header.Set(eventsub.HeaderMessageSignature, eventsub.Sign(r.secret, r.msgID, ts, b))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, hr)
	return rec
}

func (f *fixture) count(q string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, q, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
	return n
}

// jobsOf counts River jobs of a kind.
func (f *fixture) jobsOf(kind string) int {
	return f.count(`SELECT count(*) FROM river_job WHERE kind = $1`, kind)
}

// inboxRow inserts an inbox row directly (for actions, settle and apply tests).
type row struct {
	state, reason, status, wanted, auctionID, reward string
	amount                                           int64
	received                                         time.Time
}

func (f *fixture) addRow(r row) (id, external string) {
	f.t.Helper()
	id = uuid.Must(uuid.NewV7()).String()
	external = "ext-" + id
	if r.state == "" {
		r.state = "delivered"
	}
	if r.status == "" {
		r.status = "unfulfilled"
	}
	if r.reward == "" {
		r.reward = ourReward
	}
	if r.amount == 0 {
		r.amount = 100
	}
	if r.received.IsZero() {
		r.received = time.Now()
	}
	var part string
	if err := f.pool.QueryRow(f.ctx, `
		INSERT INTO participants (id, streamer_id, source, source_user_key, nickname)
		VALUES ($1, $2, 'twitch', $3, $4) RETURNING id::text`,
		uuid.Must(uuid.NewV7()), f.streamer, "u-"+id, "viewer-"+id[len(id)-4:]).Scan(&part); err != nil {
		f.t.Fatal(err)
	}
	seq := any(nil)
	if r.state == "delivered" {
		seq = 1
	}
	f.exec(`INSERT INTO inbox (id, streamer_id, connection_id, source, external_id, participant_id, amount, reward_id,
		received_at, state, reason, auction_id, consumed_seq, redemption_status, status_wanted)
		VALUES ($1, $2, $3, 'twitch', $4, $5, $6, $7, $8, $9, NULLIF($10, ''), NULLIF($11, '')::uuid, $12, $13, NULLIF($14, ''))`,
		id, f.streamer, f.connID, external, part, r.amount, r.reward, r.received, r.state, r.reason, r.auctionID, seq, r.status, r.wanted)
	return id, external
}

func (f *fixture) inbox(id string) (state, reason, status, wanted, statusError string) {
	f.t.Helper()
	if err := f.pool.QueryRow(f.ctx, `SELECT state, coalesce(reason, ''), redemption_status, coalesce(status_wanted, ''), coalesce(status_error, '')
		FROM inbox WHERE id = $1`, id).Scan(&state, &reason, &status, &wanted, &statusError); err != nil {
		f.t.Fatal(err)
	}
	return
}

// fakeTwitch implements integrations.Redemptions over an in-memory status table.
type fakeTwitch struct {
	mu       sync.Mutex
	status   map[string]string // external id → status
	reward   map[string]string // external id → reward id
	calls    []string          // "update reward n status" / "get reward n"
	failNext error
	getErr   error           // returned by every GetRedemptions while set
	down     bool            // every call answers ErrUnavailable
	missing  map[string]bool // reward ids deleted
}

func newFakeTwitch() *fakeTwitch {
	return &fakeTwitch{status: map[string]string{}, reward: map[string]string{}, missing: map[string]bool{}}
}

func (f *fakeTwitch) add(ext, reward, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status[ext], f.reward[ext] = status, reward
}

func (f *fakeTwitch) UpdateRedemptionStatus(_ context.Context, _, rewardID string, ids []string, status string) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprintf("update %s %d %s", rewardID, len(ids), status))
	if len(ids) > 50 {
		return nil, fmt.Errorf("more than 50 ids")
	}
	if f.down {
		return nil, twitch.ErrUnavailable
	}
	if err := f.failNext; err != nil {
		f.failNext = nil
		return nil, err
	}
	if f.missing[rewardID] {
		return nil, twitch.ErrNotFound
	}
	out := map[string]string{}
	found := 0
	for _, id := range ids {
		if f.reward[id] == rewardID {
			found++
		}
	}
	if found == 0 {
		return nil, twitch.ErrNotFound // like Twitch: none of the ids exist
	}
	for _, id := range ids {
		if st, ok := f.status[id]; ok && st == "unfulfilled" && f.reward[id] == rewardID {
			f.status[id] = status
			out[id] = status
		}
	}
	return out, nil
}

func (f *fakeTwitch) GetRedemptions(_ context.Context, _, rewardID string, ids []string) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprintf("get %s %d", rewardID, len(ids)))
	if f.getErr != nil {
		return nil, f.getErr
	}
	if f.missing[rewardID] {
		return nil, twitch.ErrNotFound
	}
	out := map[string]string{}
	for _, id := range ids {
		if st, ok := f.status[id]; ok && f.reward[id] == rewardID {
			out[id] = st
		}
	}
	return out, nil
}

// runWorker starts a River worker client with the ingest workers (inbox queue on).
func (f *fixture) runWorker() *river.Client[pgx.Tx] {
	f.t.Helper()
	c, err := jobs.NewWorkerClient(jobs.Deps{Pool: f.pool, Logger: slog.New(slog.DiscardHandler), Inbox: true,
		AuthStore: auth.NewStore(f.pool), WheelStore: wheel.NewStore(f.pool, wheel.Options{}),
		Register: []func(*river.Workers){f.svc.AddWorkers}, Periodic: f.svc.PeriodicJobs()})
	if err != nil {
		f.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(f.ctx)
	if err := c.Start(ctx); err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() {
		stop, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_ = c.Stop(stop)
		cancel()
	})
	return c
}

// metricValue reads a counter or gauge, or a histogram's sample count.
func metricValue(m prometheus.Metric) float64 {
	var d clientmodel.Metric
	if err := m.Write(&d); err != nil {
		return -1
	}
	if c := d.GetCounter(); c != nil {
		return c.GetValue()
	}
	if h := d.GetHistogram(); h != nil {
		return float64(h.GetSampleCount())
	}
	return d.GetGauge().GetValue()
}

// wrapServer is the router's chain around the webhook: client IP and the 64 KiB limit.
func wrapServer(h http.Handler) http.Handler {
	return httpx.Chain(http.MaxBytesHandler(h, 64<<10), httpx.RealIP(slog.New(slog.DiscardHandler), nil, ""))
}
