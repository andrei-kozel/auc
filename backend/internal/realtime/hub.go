// Package realtime is the WebSocket gateway for privileged clients — the streamer and
// moderators (ADR-0005). Anonymous viewers never hold a socket; public pages poll cached
// HTTP snapshots instead.
//
// Rules (docs/architecture/README.md, item 2):
//   - authenticate from the session cookie before the upgrade; check Origin;
//   - clear the HTTP server's read/write deadlines before Accept (they would kill an idle
//     socket after 15 s) and use per-message deadlines instead;
//   - read limit 16 KiB, a message rate limit, and caps per IP and per process;
//   - one writer goroutine per socket fed by a bounded queue; a client that cannot keep up
//     is closed with 4008 and reloads its snapshot;
//   - ping every 25 s;
//   - Drain closes every socket with 1012 and a randomised reconnect hint so reconnects
//     spread out (ADR-0010).
//
// Snapshot-on-subscribe and resume by seq arrive with the auction engine (M1-04).
package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/time/rate"

	"auc/backend/internal/platform/httpx"
)

// Principal is the authenticated user behind a socket.
type Principal struct {
	UserID string
}

// Authenticator resolves the request's session. A non-nil error means 401.
type Authenticator func(r *http.Request) (Principal, error)

// Authorizer decides whether p may subscribe to an auction. Return ErrNotFound or
// ErrForbidden; any other error is reported as unavailable.
type Authorizer func(ctx context.Context, p Principal, auctionID string) error

// Errors an Authorizer returns.
var (
	ErrNotFound  = errors.New("realtime: auction not found")
	ErrForbidden = errors.New("realtime: not allowed")
)

// Options tune the hub. Zero values get the defaults in withDefaults.
type Options struct {
	OriginPatterns   []string // host patterns allowed besides the request host, e.g. "auc.example"
	MaxConns         int
	MaxPerIP         int
	SendQueue        int
	PingInterval     time.Duration
	WriteTimeout     time.Duration
	ReadLimit        int64
	MaxSubscriptions int
	MessageRate      rate.Limit // client messages per second
	MessageBurst     int
	MaxReconnectHint time.Duration // upper bound of the random reconnect hint sent on drain
	OnConnChange     func(delta int)
}

func (o Options) withDefaults() Options {
	if o.MaxConns <= 0 {
		o.MaxConns = 10_000
	}
	if o.MaxPerIP <= 0 {
		o.MaxPerIP = 20
	}
	if o.SendQueue <= 0 {
		o.SendQueue = 64
	}
	if o.PingInterval <= 0 {
		o.PingInterval = 25 * time.Second
	}
	if o.WriteTimeout <= 0 {
		o.WriteTimeout = 10 * time.Second
	}
	if o.ReadLimit <= 0 {
		o.ReadLimit = 16 << 10
	}
	if o.MaxSubscriptions <= 0 {
		o.MaxSubscriptions = 8
	}
	if o.MessageRate <= 0 {
		o.MessageRate = 20
	}
	if o.MessageBurst <= 0 {
		o.MessageBurst = 40
	}
	if o.MaxReconnectHint <= 0 {
		o.MaxReconnectHint = 3 * time.Second
	}
	return o
}

// Hub tracks sockets and their auction subscriptions on this instance. Cross-instance
// fan-out (Valkey pub/sub) arrives in Stage 2 (ADR-0006).
type Hub struct {
	logger    *slog.Logger
	authn     Authenticator
	authz     Authorizer
	opts      Options
	draining  atomic.Bool
	wg        sync.WaitGroup
	mu        sync.RWMutex
	conns     map[*conn]struct{}
	byAuction map[string]map[*conn]struct{}
	perIP     map[netip.Addr]int
}

// NewHub creates a hub. authz may be nil, which refuses every subscription.
func NewHub(logger *slog.Logger, authn Authenticator, authz Authorizer, opts Options) *Hub {
	if authz == nil {
		authz = func(context.Context, Principal, string) error { return ErrNotFound }
	}
	return &Hub{
		logger: logger, authn: authn, authz: authz, opts: opts.withDefaults(),
		conns: map[*conn]struct{}{}, byAuction: map[string]map[*conn]struct{}{}, perIP: map[netip.Addr]int{},
	}
}

// Conns returns the number of open sockets.
func (h *Hub) Conns() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.conns)
}

// ServeHTTP upgrades an authenticated request to a WebSocket and serves it until it closes.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.draining.Load() {
		w.Header().Set("Retry-After", "1")
		httpx.WriteError(w, http.StatusServiceUnavailable, "unavailable", "server restarting")
		return
	}
	p, err := h.authn(r)
	if err != nil {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "log in first")
		return
	}
	ip := httpx.ClientIP(r.Context())
	if status := h.reserve(ip); status != 0 {
		httpx.WriteError(w, status, "rate_limited", "too many connections")
		return
	}
	registered := false
	defer func() {
		if !registered {
			h.release(ip)
		}
	}()

	// The server's ReadTimeout/WriteTimeout were set on this connection before the handler
	// ran; left alone they would close an idle socket. Per-message deadlines replace them.
	rc := http.NewResponseController(w)
	if err := rc.SetReadDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
		h.logger.Warn("ws: clear read deadline", "err", err)
	}
	if err := rc.SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
		h.logger.Warn("ws: clear write deadline", "err", err)
	}

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: h.opts.OriginPatterns})
	if err != nil {
		return // Accept already wrote the response (403 for a bad Origin, 400 otherwise)
	}
	ws.SetReadLimit(h.opts.ReadLimit)

	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	c := &conn{
		hub: h, ws: ws, principal: p, ip: ip,
		send: make(chan []byte, h.opts.SendQueue), subs: map[string]struct{}{},
		ctx: ctx, cancel: cancel,
		limiter: rate.NewLimiter(h.opts.MessageRate, h.opts.MessageBurst),
	}
	if !h.register(c) {
		cancel()
		_ = ws.Close(CloseServiceRestart, h.reconnectReason())
		return
	}
	registered = true
	defer h.unregister(c)

	h.wg.Go(c.writeLoop)
	c.enqueue(mustJSON(ServerMessage{Type: MsgHello, ServerTime: time.Now().UnixMilli(), HeartbeatMs: h.opts.PingInterval.Milliseconds()}))
	c.readLoop()
}

// Publish sends an event to every socket subscribed to the auction. It never blocks: a socket
// whose queue is full is closed with 4008 and resyncs.
func (h *Hub) Publish(auctionID string, seq int64, event json.RawMessage) {
	msg := mustJSON(ServerMessage{Type: MsgEvent, AuctionID: auctionID, Seq: seq, Event: event})
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.byAuction[auctionID] {
		c.enqueue(msg)
	}
}

// CloseUser closes every socket of a user, e.g. 4401 on logout or 4403 when a moderator's
// permission is revoked (ADR-0011).
func (h *Hub) CloseUser(userID string, code websocket.StatusCode, reason string) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.conns {
		if c.principal.UserID == userID {
			go c.close(code, reason)
		}
	}
}

// Drain refuses new sockets and closes the open ones with 1012, each with a random
// reconnect hint. It returns when every socket goroutine has exited or ctx is done.
func (h *Hub) Drain(ctx context.Context) error {
	h.draining.Store(true)
	h.mu.RLock()
	for c := range h.conns {
		go c.close(CloseServiceRestart, h.reconnectReason())
	}
	h.mu.RUnlock()

	done := make(chan struct{})
	go func() { h.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		h.mu.RLock()
		for c := range h.conns {
			_ = c.ws.CloseNow()
		}
		h.mu.RUnlock()
		return ctx.Err()
	}
}

func (h *Hub) reconnectReason() string {
	hint := rand.Int64N(int64(h.opts.MaxReconnectHint)) // jitter, not a secret
	return string(mustJSON(CloseReason{ReconnectInMs: time.Duration(hint).Milliseconds()}))
}

func (h *Hub) reserve(ip netip.Addr) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.conns) >= h.opts.MaxConns {
		return http.StatusServiceUnavailable
	}
	if h.perIP[ip] >= h.opts.MaxPerIP {
		return http.StatusTooManyRequests
	}
	h.perIP[ip]++
	return 0
}

func (h *Hub) release(ip netip.Addr) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.releaseLocked(ip)
}

func (h *Hub) releaseLocked(ip netip.Addr) {
	if h.perIP[ip] <= 1 {
		delete(h.perIP, ip)
	} else {
		h.perIP[ip]--
	}
}

func (h *Hub) register(c *conn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.draining.Load() {
		return false
	}
	h.conns[c] = struct{}{}
	h.wg.Add(1) // matched in unregister; Drain waits for the reader to exit
	if h.opts.OnConnChange != nil {
		h.opts.OnConnChange(1)
	}
	return true
}

func (h *Hub) unregister(c *conn) {
	c.cancel()
	h.mu.Lock()
	delete(h.conns, c)
	for id := range c.subs {
		h.removeSubLocked(id, c)
	}
	h.releaseLocked(c.ip)
	h.mu.Unlock()
	_ = c.ws.CloseNow()
	if h.opts.OnConnChange != nil {
		h.opts.OnConnChange(-1)
	}
	h.wg.Done()
}

func (h *Hub) subscribe(c *conn, auctionID string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := c.subs[auctionID]; ok {
		return nil
	}
	if len(c.subs) >= h.opts.MaxSubscriptions {
		return errTooManySubs
	}
	c.subs[auctionID] = struct{}{}
	set := h.byAuction[auctionID]
	if set == nil {
		set = map[*conn]struct{}{}
		h.byAuction[auctionID] = set
	}
	set[c] = struct{}{}
	return nil
}

func (h *Hub) unsubscribe(c *conn, auctionID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(c.subs, auctionID)
	h.removeSubLocked(auctionID, c)
}

func (h *Hub) removeSubLocked(auctionID string, c *conn) {
	if set := h.byAuction[auctionID]; set != nil {
		delete(set, c)
		if len(set) == 0 {
			delete(h.byAuction, auctionID)
		}
	}
}

var errTooManySubs = errors.New("realtime: too many subscriptions")

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // only our own fixed message types are marshalled
	}
	return b
}
