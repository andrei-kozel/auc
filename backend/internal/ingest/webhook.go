package ingest

import (
	"container/list"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"auc/backend/internal/integrations"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/twitch/eventsub"
)

// Webhook limits (m3-design §6.1).
const (
	failLimit        = 20          // failed verifications per IP and minute before 429
	failWindow       = time.Minute // the window, and how long the 429 lasts
	maxInFlight      = 256         // verified requests in progress per instance (→ 503), at most
	broadcasterRate  = 200         // verified requests per second per broadcaster (→ 429)
	broadcasterBurst = 2_000
	seenSize         = 10_000           // message ids remembered per instance
	seenTTL          = 15 * time.Minute // longer than the 10-minute replay window
	webhookTimeout   = 8 * time.Second  // Twitch wants an answer within a few seconds
)

// Webhook results (auc_webhook_requests_total{result}).
const (
	resultOK             = "ok"
	resultBadSignature   = "bad_signature"
	resultStale          = "stale"
	resultFailureLimited = "failure_limited"
	resultRateLimited    = "rate_limited"
	resultDuplicate      = "duplicate"
	resultIgnored        = "ignored"
	resultError          = "error"
)

// WebhookOptions configure the Twitch EventSub receiver.
type WebhookOptions struct {
	Logger  *slog.Logger
	Secrets []string // TWITCH_EVENTSUB_SECRET; every one verifies
	Ingest  *Service
	// Events handles the messages that concern connections rather than payments.
	Events integrations.Events
	// MaxInFlight bounds verified requests in progress (→ 503); each holds a database
	// connection, so keep it near half the pool. 0: 256.
	MaxInFlight int
	Now         func() time.Time // nil: time.Now
}

// Webhook serves POST /webhooks/twitch (m3-design §6.1). The router gives it its own chain
// (64 KiB body limit, no public per-IP limiter).
type Webhook struct {
	opts  WebhookOptions
	log   *slog.Logger
	fails *failLimiter
	seen  *seenIDs

	inFlight chan struct{}
	bucketMu sync.Mutex
	buckets  map[string]*rate.Limiter
	bucketAt map[string]time.Time
}

// NewWebhook returns the receiver; run Run for its janitor.
func NewWebhook(opts WebhookOptions) *Webhook {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Webhook{
		opts: opts, log: opts.Logger,
		fails:    newFailLimiter(),
		seen:     newSeenIDs(seenSize, seenTTL),
		inFlight: make(chan struct{}, inFlightLimit(opts.MaxInFlight)),
		buckets:  map[string]*rate.Limiter{},
		bucketAt: map[string]time.Time{},
	}
}

func inFlightLimit(n int) int {
	if n <= 0 || n > maxInFlight {
		return maxInFlight
	}
	return n
}

// Run evicts idle limiter state until ctx is done.
func (h *Webhook) Run(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			h.fails.evict(now)
			h.evictBuckets(now)
		}
	}
}

func (h *Webhook) count(result string) {
	h.opts.Ingest.m.webhooks.WithLabelValues("twitch", result).Inc()
}

// ServeHTTP handles one EventSub delivery.
func (h *Webhook) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	now := h.opts.Now()
	ip := httpx.ClientIP(r.Context())

	// An IP with too many failed verifications is refused before anything is read.
	if wait := h.fails.blocked(ip, now); wait > 0 {
		h.count(resultFailureLimited)
		httpx.Shed(r)
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(wait.Seconds()+0.999))))
		httpx.WriteError(w, http.StatusTooManyRequests, "rate_limited", "too many failed verifications")
		return
	}

	// The raw body (the signature covers it byte for byte) and the required headers.
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			h.count(resultError)
			httpx.WriteError(w, http.StatusRequestEntityTooLarge, "bad_request", "body too large")
			return
		}
		h.count(resultError)
		httpx.WriteError(w, http.StatusBadRequest, "bad_request", "unreadable body")
		return
	}
	id := r.Header.Get(eventsub.HeaderMessageID)
	if id == "" || len(id) > eventsub.MaxMessageIDLen || r.Header.Get(eventsub.HeaderMessageTimestamp) == "" ||
		r.Header.Get(eventsub.HeaderMessageSignature) == "" || r.Header.Get(eventsub.HeaderMessageType) == "" {
		h.fails.fail(ip, now)
		h.count(resultBadSignature)
		httpx.WriteError(w, http.StatusBadRequest, "bad_request", "missing EventSub headers")
		return
	}

	// Signature and replay window. Only forgeries count against the IP (bad signature,
	// missing or malformed headers): a stale timestamp is Twitch's own resend after an
	// outage, or clock drift, and Twitch sends from shared IPs.
	switch err := eventsub.Verify(r.Header, body, h.opts.Secrets, now); {
	case errors.Is(err, eventsub.ErrStale):
		h.count(resultStale)
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "stale message")
		return
	case errors.Is(err, eventsub.ErrMissingHeader):
		h.fails.fail(ip, now)
		h.count(resultBadSignature)
		httpx.WriteError(w, http.StatusBadRequest, "bad_request", "malformed EventSub headers")
		return
	case err != nil:
		h.fails.fail(ip, now)
		h.count(resultBadSignature)
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "bad signature")
		return
	}

	// The message type header is not signed (Twitch's design); it only selects the
	// challenge answer and revocations. Notifications are dispatched on the subscription type
	// from the signed body.
	env, err := eventsub.ParseEnvelope(body)
	if err != nil {
		// Signed by Twitch, so not an attack; nothing to do with it.
		h.log.ErrorContext(r.Context(), "webhook: undecodable body", "err", err)
		h.count(resultIgnored)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	msgType := r.Header.Get(eventsub.HeaderMessageType)

	// Bounds after verification; they only matter with a leaked secret. Twitch retries
	// 5xx and 429.
	select {
	case h.inFlight <- struct{}{}:
		defer func() { <-h.inFlight }()
	default:
		h.count(resultRateLimited)
		httpx.Shed(r)
		w.Header().Set("Retry-After", "1")
		httpx.WriteError(w, http.StatusServiceUnavailable, "unavailable", "busy")
		return
	}
	if b := env.Subscription.Condition.BroadcasterUserID; b != "" && !h.allowBroadcaster(b, now) {
		h.count(resultRateLimited)
		httpx.Shed(r)
		w.Header().Set("Retry-After", "1")
		httpx.WriteError(w, http.StatusTooManyRequests, "rate_limited", "too many events")
		return
	}

	// The challenge is answered every time it comes (a resend needs the body again).
	if msgType == eventsub.MessageVerification {
		h.verification(w, r, env)
		return
	}

	// Fast path for resends; correctness rests on the inbox key, not on this.
	if h.seen.has(id, now) {
		h.count(resultDuplicate)
		w.WriteHeader(http.StatusNoContent)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), webhookTimeout)
	defer cancel()
	result, err := h.dispatch(ctx, msgType, env, body)
	if err != nil {
		// Nothing was acknowledged: Twitch resends (I2). Twitch hanging up is not our error.
		level := slog.LevelError
		if r.Context().Err() != nil {
			level = slog.LevelWarn
		}
		h.log.Log(ctx, level, "webhook: handling failed", "err", err, "message_type", msgType,
			"subscription_type", env.Subscription.Type, "request_id", httpx.RequestID(r.Context()))
		h.count(resultError)
		httpx.WriteError(w, http.StatusInternalServerError, "internal", "try again")
		return
	}
	h.seen.add(id, now)
	h.count(result)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Webhook) verification(w http.ResponseWriter, r *http.Request, env eventsub.Envelope) {
	if err := h.opts.Events.Verified(r.Context(), env.Subscription.ID); err != nil {
		h.log.ErrorContext(r.Context(), "webhook: verification failed", "err", err)
		h.count(resultError)
		httpx.WriteError(w, http.StatusInternalServerError, "internal", "try again")
		return
	}
	h.count(resultOK)
	w.Header().Set("Content-Type", "text/plain")
	w.Header().Set("Content-Length", strconv.Itoa(len(env.Challenge)))
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, env.Challenge)
}

// dispatch handles a verified notification or revocation and returns the metric result.
func (h *Webhook) dispatch(ctx context.Context, msgType string, env eventsub.Envelope, body []byte) (string, error) {
	sub := env.Subscription
	switch msgType {
	case eventsub.MessageRevocation:
		return resultOK, h.opts.Events.Revoked(ctx, sub)
	case eventsub.MessageNotification:
	default:
		return resultIgnored, nil
	}
	if sub.Version != eventsub.Version1 {
		return resultIgnored, nil
	}
	switch sub.Type {
	case eventsub.TypeRedemptionAdd:
		ev, err := eventsub.DecodeEvent[eventsub.RedemptionEvent](env)
		if err != nil {
			h.log.ErrorContext(ctx, "webhook: undecodable redemption", "err", err)
			return resultIgnored, nil
		}
		conn, ok, err := h.connection(ctx, ev)
		if err != nil || !ok {
			return resultIgnored, err
		}
		if _, err := h.opts.Ingest.insert(ctx, conn, ev, env.Event); err != nil {
			if errors.Is(err, errIgnored) {
				return resultIgnored, nil
			}
			return "", err
		}
		return resultOK, nil
	case eventsub.TypeRedemptionUpdate:
		ev, err := eventsub.DecodeEvent[eventsub.RedemptionEvent](env)
		if err != nil {
			h.log.ErrorContext(ctx, "webhook: undecodable redemption update", "err", err)
			return resultIgnored, nil
		}
		// A known row is updated by its external id, whatever happened to the reward since.
		conn, ok, err := h.opts.Ingest.opts.Directory.ByBroadcaster(ctx, ev.BroadcasterUserID)
		if err != nil || !ok {
			return resultIgnored, err
		}
		changed, err := h.opts.Ingest.UpdateFromTwitch(ctx, conn, ev, env.Event)
		if err != nil || !changed {
			return resultIgnored, err
		}
		return resultOK, nil
	case eventsub.TypeRewardUpdate, eventsub.TypeRewardRemove:
		ev, err := eventsub.DecodeEvent[eventsub.RewardEvent](env)
		if err != nil {
			h.log.ErrorContext(ctx, "webhook: undecodable reward event", "err", err)
			return resultIgnored, nil
		}
		if sub.Type == eventsub.TypeRewardUpdate {
			return resultOK, h.opts.Events.RewardUpdated(ctx, ev)
		}
		return resultOK, h.opts.Events.RewardRemoved(ctx, ev)
	case eventsub.TypeAuthorizationRevoke:
		ev, err := eventsub.DecodeEvent[eventsub.RevokeEvent](env)
		if err != nil {
			h.log.ErrorContext(ctx, "webhook: undecodable revoke event", "err", err)
			return resultIgnored, nil
		}
		return resultOK, h.opts.Events.AuthorizationRevoked(ctx, ev)
	}
	return resultIgnored, nil
}

// connection resolves a redemption to our connection; ok is false for a channel nobody
// connected or a reward that is not ours (another reward on the channel).
func (h *Webhook) connection(ctx context.Context, ev eventsub.RedemptionEvent) (integrations.Connection, bool, error) {
	dir := h.opts.Ingest.opts.Directory
	conn, ok, err := dir.ByBroadcaster(ctx, ev.BroadcasterUserID)
	if err != nil || !ok {
		return conn, false, err
	}
	owns, err := dir.OwnsReward(ctx, conn.ID, ev.Reward.ID)
	if err != nil || !owns {
		return conn, false, err
	}
	return conn, true, nil
}

func (h *Webhook) allowBroadcaster(id string, now time.Time) bool {
	h.bucketMu.Lock()
	defer h.bucketMu.Unlock()
	l, ok := h.buckets[id]
	if !ok {
		l = rate.NewLimiter(broadcasterRate, broadcasterBurst)
		h.buckets[id] = l
	}
	h.bucketAt[id] = now
	return l.AllowN(now, 1)
}

func (h *Webhook) evictBuckets(now time.Time) {
	h.bucketMu.Lock()
	defer h.bucketMu.Unlock()
	for id, at := range h.bucketAt {
		// Idle long enough to be full again.
		if now.Sub(at) > 10*time.Second+time.Duration(broadcasterBurst/broadcasterRate)*time.Second {
			delete(h.buckets, id)
			delete(h.bucketAt, id)
		}
	}
}

// failLimiter counts failed verifications per client network (IPv6 /64) in a fixed
// one-minute window; at failLimit the network is refused for failWindow. Addresses live
// only in memory (ADR-0013).
type failLimiter struct {
	mu      sync.Mutex
	entries map[netip.Prefix]*failEntry
	maxKeys int
}

type failEntry struct {
	start        time.Time // of the current window
	count        int
	blockedUntil time.Time
}

func newFailLimiter() *failLimiter {
	return &failLimiter{entries: map[netip.Prefix]*failEntry{}, maxKeys: 100_000}
}

func failKey(ip netip.Addr) netip.Prefix {
	ip = ip.Unmap()
	bits := 32
	if ip.Is6() {
		bits = 64
	}
	p, err := ip.Prefix(bits)
	if err != nil {
		return netip.Prefix{}
	}
	return p
}

// blocked returns how long the network is still refused, or 0.
func (l *failLimiter) blocked(ip netip.Addr, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[failKey(ip)]
	if !ok || !now.Before(e.blockedUntil) {
		return 0
	}
	return e.blockedUntil.Sub(now)
}

func (l *failLimiter) fail(ip netip.Addr, now time.Time) {
	key := failKey(ip)
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[key]
	if !ok {
		if len(l.entries) >= l.maxKeys {
			l.evictLocked(now)
		}
		e = &failEntry{start: now}
		l.entries[key] = e
	}
	if now.Sub(e.start) >= failWindow {
		e.start, e.count = now, 0
	}
	e.count++
	if e.count >= failLimit {
		e.blockedUntil = now.Add(failWindow)
	}
}

func (l *failLimiter) evict(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.evictLocked(now)
}

func (l *failLimiter) evictLocked(now time.Time) {
	for k, e := range l.entries {
		if now.Sub(e.start) >= failWindow && !now.Before(e.blockedUntil) {
			delete(l.entries, k)
		}
	}
	if len(l.entries) >= l.maxKeys { // a flood of fresh addresses: drop arbitrary ones
		n := 0
		for k := range l.entries {
			delete(l.entries, k)
			if n++; n >= l.maxKeys/10 {
				break
			}
		}
	}
}

// seenIDs is an LRU of message ids with a TTL.
type seenIDs struct {
	mu    sync.Mutex
	size  int
	ttl   time.Duration
	order *list.List // front = newest; values are *seenEntry
	index map[string]*list.Element
}

type seenEntry struct {
	id string
	at time.Time
}

func newSeenIDs(size int, ttl time.Duration) *seenIDs {
	return &seenIDs{size: size, ttl: ttl, order: list.New(), index: map[string]*list.Element{}}
}

func (s *seenIDs) has(id string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	el, ok := s.index[id]
	if !ok {
		return false
	}
	if now.Sub(el.Value.(*seenEntry).at) > s.ttl {
		s.order.Remove(el)
		delete(s.index, id)
		return false
	}
	return true
}

func (s *seenIDs) add(id string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if el, ok := s.index[id]; ok {
		el.Value.(*seenEntry).at = now
		s.order.MoveToFront(el)
		return
	}
	s.index[id] = s.order.PushFront(&seenEntry{id: id, at: now})
	for s.order.Len() > s.size {
		old := s.order.Back()
		s.order.Remove(old)
		delete(s.index, old.Value.(*seenEntry).id)
	}
}
