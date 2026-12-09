// Package realtime is the WebSocket gateway for privileged clients — the streamer and
// moderators (ADR-0005). Anonymous viewers never hold a socket; public pages poll cached
// HTTP snapshots instead.
//
// Rules (docs/architecture/README.md, item 2):
//   - check Origin first (exact match against ALLOWED_ORIGINS), then authenticate from the
//     session cookie, both before the upgrade;
//   - clear the HTTP server's read/write deadlines before Accept (they would kill an idle
//     socket after 15 s) and use per-message deadlines instead;
//   - read limit 16 KiB, a message rate limit, and caps per IP and per process;
//   - one writer goroutine per socket fed by a bounded queue; a client that cannot keep up
//     is closed with 4008 and reloads its snapshot;
//   - ping every 25 s;
//   - Drain closes every socket with 1012 and a randomised reconnect hint so reconnects
//     spread out (ADR-0010).
//
// Subscriptions are served by a Feed (the auction engine): the auction's actor sends the
// first frame (a snapshot, or a replay of the events after afterSeq) and then one `events`
// frame per commit batch, straight into the socket's queue (docs/architecture/m1-design.md §6).
package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/time/rate"

	"auc/backend/internal/platform/httpx"
)

// Principal is the authenticated user behind a socket.
type Principal struct {
	UserID    string
	SessionID string // the login session the socket was opened with; see CloseSession
	// Valid re-checks the session behind the socket; nil means never re-checked. It runs
	// on every ping: ErrUnauthenticated (the session expired, was cleaned up or revoked on
	// another instance) closes the socket with 4401; any other error (a store outage)
	// keeps it open.
	Valid func(ctx context.Context) error
}

// Authenticator resolves the request's session. Return ErrUnauthenticated (possibly
// wrapped) when there is no valid session, which is answered with 401; any other error
// is logged and answered with 503, so a database outage does not log clients out.
type Authenticator func(r *http.Request) (Principal, error)

// Subscriber receives the frames of one subscription. Enqueue must not block: a socket that
// cannot keep up is closed with 4008. Ended tells the subscriber that the feed has ended the
// subscription by itself (its reader lost access; the forbidden error went out first) and
// sends nothing more for it; it must not block either, and may come before Subscribe
// returns or after the subscription was cancelled.
type Subscriber interface {
	Enqueue(msg []byte)
	Ended(auctionID string)
}

// Feed serves auction subscriptions. Subscribe authorises p, sends the first frame to s
// (snapshot or replay, §6.2) before it returns, and keeps sending every later batch until
// cancel is called. cancel never blocks and may be called more than once. Errors are
// ErrNotFound, ErrForbidden, ErrBusy or anything else (reported as unavailable).
type Feed interface {
	Subscribe(ctx context.Context, p Principal, auctionID string, afterSeq int64, s Subscriber) (cancel func(), err error)
}

// Errors a Feed returns.
var (
	ErrNotFound  = errors.New("realtime: auction not found")
	ErrForbidden = errors.New("realtime: not allowed")
	ErrBusy      = errors.New("realtime: busy")
)

// ErrUnauthenticated is what an Authenticator returns when the request has no valid session.
var ErrUnauthenticated = errors.New("realtime: not authenticated")

// Options tune the hub. Zero values get the defaults in withDefaults.
type Options struct {
	// AllowedOrigins are the exact origins (scheme://host[:port]) a socket may be opened
	// from, e.g. "https://auc.example". An empty or "null" Origin is always refused.
	AllowedOrigins []string
	MaxConns       int
	MaxPerIP       int
	MaxPerUser     int // sockets per account across all addresses (10)
	SendQueue      int
	// SendQueueBytes bounds the bytes waiting in a socket's queue (8 MiB); a client that
	// lets more pile up is closed with 4008. One frame is always accepted into an empty
	// queue, so a snapshot larger than the bound still goes out.
	SendQueueBytes   int64
	SubscribeRate    rate.Limit // subscribe messages per second per socket (1)
	SubscribeBurst   int        // (8)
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
	if o.MaxPerUser <= 0 {
		o.MaxPerUser = 10
	}
	if o.SendQueue <= 0 {
		o.SendQueue = 64
	}
	if o.SendQueueBytes <= 0 {
		o.SendQueueBytes = 8 << 20
	}
	if o.SubscribeRate <= 0 {
		o.SubscribeRate = 1
	}
	if o.SubscribeBurst <= 0 {
		o.SubscribeBurst = 8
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
	logger   *slog.Logger
	authn    Authenticator
	feed     Feed
	opts     Options
	draining atomic.Bool
	wg       sync.WaitGroup
	mu       sync.RWMutex
	conns    map[*conn]struct{}
	pending  int                  // reserved by reserve, not yet registered; counts towards MaxConns
	perIP    map[netip.Prefix]int // by ipKey: IPv4 address, IPv6 /64
	perUser  map[string]int       // by user id, reserved and registered
	// originPatterns are AllowedOrigins escaped for the library's own check (path.Match).
	originPatterns []string
}

// NewHub creates a hub. feed may be nil, which answers every subscription with
// auction_not_found.
func NewHub(logger *slog.Logger, authn Authenticator, feed Feed, opts Options) *Hub {
	if feed == nil {
		feed = noFeed{}
	}
	opts = opts.withDefaults()
	patterns := make([]string, len(opts.AllowedOrigins))
	for i, o := range opts.AllowedOrigins {
		patterns[i] = escapeGlob(o)
	}
	return &Hub{
		logger: logger, authn: authn, feed: feed, opts: opts,
		conns: map[*conn]struct{}{}, perIP: map[netip.Prefix]int{}, perUser: map[string]int{},
		originPatterns: patterns,
	}
}

type noFeed struct{}

func (noFeed) Subscribe(context.Context, Principal, string, int64, Subscriber) (func(), error) {
	return nil, ErrNotFound
}

// escapeGlob makes an origin a literal path.Match pattern, which is how coder/websocket
// compares OriginPatterns: "[::1]" in an IPv6 origin would otherwise be a character class.
// A pattern containing "://" is matched against scheme://host, so the scheme counts.
func escapeGlob(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\\', '*', '?', '[', ']':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Conns returns the number of open sockets.
func (h *Hub) Conns() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.conns)
}

// ServeHTTP upgrades an authenticated request to a WebSocket and serves it until it closes.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Origin first, before any session lookup or reservation. coder/websocket's own check
	// lets an empty Origin through and accepts any scheme when the host equals r.Host, so
	// it is only the second line of defence.
	if !httpx.OriginAllowed(r.Header.Get("Origin"), h.opts.AllowedOrigins) {
		httpx.WriteError(w, http.StatusForbidden, "forbidden", "origin not allowed")
		return
	}
	if h.draining.Load() {
		w.Header().Set("Retry-After", "1")
		httpx.WriteError(w, http.StatusServiceUnavailable, "unavailable", "server restarting")
		return
	}
	p, err := h.authn(r)
	switch {
	case errors.Is(err, ErrUnauthenticated):
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "log in first")
		return
	case err != nil:
		h.logger.ErrorContext(r.Context(), "ws: authenticate", "err", err)
		w.Header().Set("Retry-After", "1")
		httpx.WriteError(w, http.StatusServiceUnavailable, "unavailable", "try again")
		return
	}
	ip := ipKey(httpx.ClientIP(r.Context()))
	switch h.reserve(ip, p.UserID) {
	case http.StatusServiceUnavailable:
		w.Header().Set("Retry-After", "1")
		httpx.WriteError(w, http.StatusServiceUnavailable, "unavailable", "server is full")
		return
	case http.StatusTooManyRequests:
		// A connection cap, not a token bucket: a slot frees when one of the client's
		// sockets closes, so suggest a short wait.
		w.Header().Set("Retry-After", "5")
		httpx.WriteError(w, http.StatusTooManyRequests, "rate_limited", "too many connections")
		return
	}
	registered := false
	defer func() {
		if !registered {
			h.release(ip, p.UserID)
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

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: h.originPatterns})
	if err != nil {
		return // Accept already wrote the response (403 for a bad Origin, 400 otherwise)
	}
	ws.SetReadLimit(h.opts.ReadLimit)

	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	c := &conn{
		hub: h, ws: ws, principal: p, ip: ip,
		send: make(chan []byte, h.opts.SendQueue), subs: map[string]*connSub{},
		ctx: ctx, cancel: cancel,
		limiter:     rate.NewLimiter(h.opts.MessageRate, h.opts.MessageBurst),
		subsLimiter: rate.NewLimiter(h.opts.SubscribeRate, h.opts.SubscribeBurst),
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

// PublishUser sends a message to every socket of a user (the `settings` message).
func (h *Hub) PublishUser(userID string, msg ServerMessage) {
	data := mustJSON(msg)
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.conns {
		if c.principal.UserID == userID {
			c.enqueue(data)
		}
	}
}

// CloseSession closes the sockets opened with one login session, e.g. 4401 when that
// device logs out or its session is replaced by a new login.
func (h *Hub) CloseSession(sessionID string, code websocket.StatusCode, reason string) {
	if sessionID == "" {
		return
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.conns {
		if c.principal.SessionID == sessionID {
			c.closeAsync(code, reason)
		}
	}
}

// CloseUser closes every socket of a user on every session, e.g. 4401 on logout
// everywhere or 4403 when a moderator's permission is revoked (ADR-0011).
func (h *Hub) CloseUser(userID string, code websocket.StatusCode, reason string) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.conns {
		if c.principal.UserID == userID {
			c.closeAsync(code, reason)
		}
	}
}

// Drain refuses new sockets and closes the open ones with 1012, each with a random
// reconnect hint. It returns when every socket goroutine has exited or ctx is done; in the
// latter case every remaining socket is cancelled, which aborts its pending read and
// tears the connection down without waiting for the client's close reply.
func (h *Hub) Drain(ctx context.Context) error {
	h.draining.Store(true)
	for _, c := range h.snapshot() {
		c.closeAsync(CloseServiceRestart, h.reconnectReason())
	}

	done := make(chan struct{})
	go func() { h.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		// Never block under h.mu here: unregister needs it, and CloseNow can wait for a
		// close handshake that is already in progress.
		for _, c := range h.snapshot() {
			c.cancel()
			go func() { _ = c.ws.CloseNow() }()
		}
		return ctx.Err()
	}
}

// snapshot copies the open sockets so callers can act on them without holding h.mu.
func (h *Hub) snapshot() []*conn {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]*conn, 0, len(h.conns))
	for c := range h.conns {
		out = append(out, c)
	}
	return out
}

func (h *Hub) reconnectReason() string {
	hint := rand.Int64N(int64(h.opts.MaxReconnectHint)) // jitter, not a secret
	return string(mustJSON(CloseReason{ReconnectInMs: time.Duration(hint).Milliseconds()}))
}

// ipKey groups client addresses for MaxPerIP: an IPv4 address, or the /64 of an IPv6 one,
// since one subscriber usually holds a whole /64 (as httpx.IPLimiter does). An unknown
// address maps to the zero Prefix, one shared slot.
func ipKey(ip netip.Addr) netip.Prefix {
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

// reserve claims a slot before the upgrade. Reserved and registered sockets both count
// towards MaxConns, so a burst of concurrent upgrades cannot overshoot it. Per address and
// per account the answer is 429; a full process is 503. userID "" is not counted per user.
func (h *Hub) reserve(ip netip.Prefix, userID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.conns)+h.pending >= h.opts.MaxConns {
		return http.StatusServiceUnavailable
	}
	if h.perIP[ip] >= h.opts.MaxPerIP {
		return http.StatusTooManyRequests
	}
	if userID != "" && h.perUser[userID] >= h.opts.MaxPerUser {
		return http.StatusTooManyRequests
	}
	h.perIP[ip]++
	if userID != "" {
		h.perUser[userID]++
	}
	h.pending++
	return 0
}

// release gives back a reservation that never became a registered socket.
func (h *Hub) release(ip netip.Prefix, userID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pending--
	h.releaseLocked(ip, userID)
}

func (h *Hub) releaseLocked(ip netip.Prefix, userID string) {
	if h.perIP[ip] <= 1 {
		delete(h.perIP, ip)
	} else {
		h.perIP[ip]--
	}
	if userID == "" {
		return
	}
	if h.perUser[userID] <= 1 {
		delete(h.perUser, userID)
	} else {
		h.perUser[userID]--
	}
}

func (h *Hub) register(c *conn) bool {
	h.mu.Lock()
	if h.draining.Load() {
		h.mu.Unlock()
		return false // the caller releases the reservation
	}
	h.pending--
	h.conns[c] = struct{}{}
	h.wg.Add(1) // matched in unregister; Drain waits for the reader to exit
	h.mu.Unlock()
	// Outside h.mu, like the -1 in unregister: the callback never runs under the hub lock.
	if h.opts.OnConnChange != nil {
		h.opts.OnConnChange(1)
	}
	return true
}

func (h *Hub) unregister(c *conn) {
	c.cancel()
	for _, s := range c.dropAll() {
		s.cancel()
	}
	h.mu.Lock()
	delete(h.conns, c)
	h.releaseLocked(c.ip, c.principal.UserID)
	h.mu.Unlock()
	_ = c.ws.CloseNow()
	if h.opts.OnConnChange != nil {
		h.opts.OnConnChange(-1)
	}
	h.wg.Done()
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // only our own fixed message types are marshalled
	}
	return b
}
