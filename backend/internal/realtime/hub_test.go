package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// testAuth accepts the user named in the X-Test-User header, with the session in
// X-Test-Session. The user "db-down" stands for a failing session store.
func testAuth(r *http.Request) (Principal, error) {
	switch u := r.Header.Get("X-Test-User"); u {
	case "":
		return Principal{}, ErrUnauthenticated
	case "db-down":
		return Principal{}, errors.New("connection refused")
	default:
		return Principal{UserID: u, SessionID: r.Header.Get("X-Test-Session")}, nil
	}
}

// testFeed authorises like an engine would and sends a snapshot on subscribe. The auction
// "revoked" admits and then refuses inside Subscribe, as the engine's actor does when its
// grants are newer than the cache's: a forbidden frame and Ended before Subscribe returns.
type testFeed struct {
	mu   sync.Mutex
	subs map[string]map[*testSub]struct{}
	last map[string]Subscriber // the Subscriber of each auction's latest subscription
}

type testSub struct{ s Subscriber }

func newTestFeed() *testFeed {
	return &testFeed{subs: map[string]map[*testSub]struct{}{}, last: map[string]Subscriber{}}
}

func (f *testFeed) Subscribe(_ context.Context, p Principal, auctionID string, afterSeq int64, s Subscriber) (func(), error) {
	switch {
	case auctionID == "secret" && p.UserID != "owner":
		return nil, ErrForbidden
	case auctionID == "busy":
		return nil, ErrBusy
	case auctionID == "revoked":
		s.Enqueue(mustJSON(ServerMessage{Type: MsgError, AuctionID: auctionID, Code: ErrCodeForbidden}))
		s.Ended(auctionID)
		return func() {}, nil
	case auctionID != "auction-1" && auctionID != "secret":
		return nil, ErrNotFound
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last[auctionID] = s
	sub := &testSub{s: s}
	if f.subs[auctionID] == nil {
		f.subs[auctionID] = map[*testSub]struct{}{}
	}
	f.subs[auctionID][sub] = struct{}{}
	s.Enqueue(mustJSON(ServerMessage{Type: MsgSnapshot, AuctionID: auctionID, Seq: max(afterSeq, 1), State: &dto.AuctionState{Seq: 1}}))
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		delete(f.subs[auctionID], sub)
	}, nil
}

func (f *testFeed) publish(auctionID string, msg []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for sub := range f.subs[auctionID] {
		sub.s.Enqueue(msg)
	}
}

// end ends every subscription to auctionID as the engine does when a reader loses access:
// it forgets them and calls Ended.
func (f *testFeed) end(auctionID string) {
	f.mu.Lock()
	subs := f.subs[auctionID]
	delete(f.subs, auctionID)
	f.mu.Unlock()
	for sub := range subs {
		sub.s.Ended(auctionID)
	}
}

func (f *testFeed) lastSubscriber(auctionID string) Subscriber {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last[auctionID]
}

func (f *testFeed) count(auctionID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.subs[auctionID])
}

func eventsFrame(seq int64) []byte {
	return mustJSON(ServerMessage{Type: MsgEvents, AuctionID: "auction-1", Events: []dto.LiveEvent{{Seq: seq, Type: "LotAdded", Ops: []dto.Op{}}}})
}

type fixture struct {
	feed   *testFeed
	hub    *Hub
	srv    *httptest.Server
	url    string
	origin string // the test server's own origin, always allowed
}

func newFixture(t *testing.T, opts Options, configure func(*http.Server)) *fixture {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil) // the listener exists already, so its origin is known
	origin := "http://" + srv.Listener.Addr().String()
	opts.AllowedOrigins = append(opts.AllowedOrigins, origin)
	feed := newTestFeed()
	hub := NewHub(quiet, testAuth, feed, opts)
	srv.Config.Handler = httpx.Chain(hub, httpx.RealIP(nil, nil, ""))
	if configure != nil {
		configure(srv.Config)
	}
	srv.Start()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = hub.Drain(ctx)
		srv.Close()
	})
	return &fixture{feed: feed, hub: hub, srv: srv, url: "ws" + strings.TrimPrefix(srv.URL, "http"), origin: origin}
}

// dial opens a socket as user from the fixture's own (allowed) origin.
func (f *fixture) dial(t *testing.T, user string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	h := http.Header{"Origin": {f.origin}}
	if user != "" {
		h.Set("X-Test-User", user)
	}
	return f.dialHeader(t, h)
}

func (f *fixture) dialHeader(t *testing.T, h http.Header) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c, resp, err := websocket.Dial(ctx, f.url, &websocket.DialOptions{HTTPHeader: h})
	if c != nil {
		c.SetReadLimit(1 << 24)
		t.Cleanup(func() { _ = c.CloseNow() })
	}
	return c, resp, err
}

func (f *fixture) mustDial(t *testing.T, user string) *websocket.Conn {
	t.Helper()
	c, _, err := f.dial(t, user)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	return mustHello(t, c)
}

func mustHello(t *testing.T, c *websocket.Conn) *websocket.Conn {
	t.Helper()
	if hello := read(t, c); hello.Type != MsgHello || hello.ServerTime == 0 || hello.HeartbeatMs == 0 {
		t.Fatalf("first message = %+v, want hello with server time", hello)
	}
	return c
}

func read(t *testing.T, c *websocket.Conn) ServerMessage {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, data, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var m ServerMessage
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("decode %s: %v", data, err)
	}
	return m
}

func send(t *testing.T, c *websocket.Conn, m ClientMessage) {
	t.Helper()
	data, _ := json.Marshal(m)
	if err := c.Write(context.Background(), websocket.MessageText, data); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// eventually polls cond until it holds or the deadline passes.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func errorCode(t *testing.T, resp *http.Response) string {
	t.Helper()
	if resp == nil || resp.Body == nil {
		return ""
	}
	var body struct{ Code string }
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Errorf("error body: %v", err)
	}
	return body.Code
}

// readUntilClosed drains messages and returns the close status.
func readUntilClosed(t *testing.T, c *websocket.Conn) (websocket.StatusCode, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		_, _, err := c.Read(ctx)
		if err != nil {
			var ce websocket.CloseError
			if errors.As(err, &ce) {
				return ce.Code, ce.Reason
			}
			return -1, err.Error()
		}
	}
}

func TestRejectsUnauthenticatedBeforeUpgrade(t *testing.T) {
	f := newFixture(t, Options{}, nil)
	_, resp, err := f.dial(t, "")
	if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("err=%v resp=%v, want 401 before upgrade", err, resp)
	}
}

func TestAuthenticatorFailureIs503(t *testing.T) {
	f := newFixture(t, Options{}, nil)
	_, resp, err := f.dial(t, "db-down")
	if err == nil || resp == nil || resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("err=%v resp=%v, want 503 with Retry-After when the session store fails", err, resp)
	}
	if code := errorCode(t, resp); code != "unavailable" {
		t.Errorf("code = %q, want unavailable", code)
	}
}

// TestOriginIsCheckedExactlyAndFirst: only exact allowed origins pass. The library's own
// check would let an empty Origin through and accept any scheme for the request's host.
// The user "db-down" would get 503 from the authenticator, so a 403 also shows the Origin
// is checked before the session lookup.
func TestOriginIsCheckedExactlyAndFirst(t *testing.T) {
	f := newFixture(t, Options{AllowedOrigins: []string{"https://auc.example"}}, nil)
	host := strings.TrimPrefix(f.origin, "http://")
	for name, origin := range map[string]string{
		"none":                     "",
		"null":                     "null",
		"foreign":                  "https://evil.example",
		"scheme downgrade":         "http://auc.example",
		"same host, other scheme":  "https://" + host,
		"allowed origin with path": "https://auc.example/",
	} {
		h := http.Header{"X-Test-User": {"db-down"}}
		if origin != "" {
			h.Set("Origin", origin)
		}
		_, resp, err := f.dialHeader(t, h)
		if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s (%q): err=%v resp=%v, want 403", name, origin, err, resp)
		}
	}
	for _, origin := range []string{f.origin, "https://auc.example"} {
		c, _, err := f.dialHeader(t, http.Header{"X-Test-User": {"u1"}, "Origin": {origin}})
		if err != nil {
			t.Fatalf("allowed origin %q refused: %v", origin, err)
		}
		mustHello(t, c)
	}
}

// TestIPv6Origin: "[::1]" must be matched literally, not as a path.Match character class,
// by the library's second check.
func TestIPv6Origin(t *testing.T) {
	f := newFixture(t, Options{AllowedOrigins: []string{"http://[::1]:5173"}}, nil)
	c, _, err := f.dialHeader(t, http.Header{"X-Test-User": {"u1"}, "Origin": {"http://[::1]:5173"}})
	if err != nil {
		t.Fatalf("IPv6 origin refused: %v", err)
	}
	mustHello(t, c)
	if _, resp, err := f.dialHeader(t, http.Header{"X-Test-User": {"u1"}, "Origin": {"http://[::2]:5173"}}); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Errorf("other IPv6 origin: err=%v resp=%v, want 403", err, resp)
	}
}

func TestEscapeGlob(t *testing.T) {
	for in, want := range map[string]string{
		"https://auc.example": "https://auc.example",
		"http://[::1]:5173":   `http://\[::1\]:5173`,
		`a*b?c\d`:             `a\*b\?c\\d`,
	} {
		if got := escapeGlob(in); got != want {
			t.Errorf("escapeGlob(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSubscribeDeliversAndAuthorizes(t *testing.T) {
	f := newFixture(t, Options{}, nil)
	c := f.mustDial(t, "u1")

	send(t, c, ClientMessage{Type: MsgSubscribe, AuctionID: "auction-1"})
	if m := read(t, c); m.Type != MsgSnapshot || m.AuctionID != "auction-1" || m.State == nil {
		t.Fatalf("got %+v, want snapshot", m)
	}
	for id, code := range map[string]string{"secret": ErrCodeForbidden, "missing": ErrCodeAuctionNotFound, "busy": ErrCodeBusy, "": ErrCodeBadRequest} {
		send(t, c, ClientMessage{Type: MsgSubscribe, AuctionID: id})
		if m := read(t, c); m.Type != MsgError || m.Code != code {
			t.Fatalf("subscribe %q: got %+v, want error %s", id, m, code)
		}
	}

	f.feed.publish("other", eventsFrame(1)) // not subscribed: must not arrive
	f.feed.publish("auction-1", eventsFrame(7))
	m := read(t, c)
	if m.Type != MsgEvents || len(m.Events) != 1 || m.Events[0].Seq != 7 {
		t.Fatalf("got %+v, want events seq 7", m)
	}

	// A repeated subscribe replaces the subscription (resync), it does not add one.
	send(t, c, ClientMessage{Type: MsgSubscribe, AuctionID: "auction-1"})
	if m := read(t, c); m.Type != MsgSnapshot {
		t.Fatalf("resubscribe: got %+v", m)
	}
	if n := f.feed.count("auction-1"); n != 1 {
		t.Fatalf("%d subscriptions after resubscribe, want 1", n)
	}

	send(t, c, ClientMessage{Type: MsgUnsubscribe, AuctionID: "auction-1"})
	eventually(t, "unsubscribe", func() bool { return f.feed.count("auction-1") == 0 })

	// Closing the socket cancels its subscriptions.
	send(t, c, ClientMessage{Type: MsgSubscribe, AuctionID: "auction-1"})
	read(t, c)
	_ = c.Close(websocket.StatusNormalClosure, "")
	eventually(t, "cancel on close", func() bool { return f.feed.count("auction-1") == 0 })
}

func TestPublishUser(t *testing.T) {
	f := newFixture(t, Options{}, nil)
	a := f.mustDial(t, "u1")
	b := f.mustDial(t, "u2")
	f.hub.PublishUser("u1", ServerMessage{Type: MsgSettings, Version: 3})
	if m := read(t, a); m.Type != MsgSettings || m.Version != 3 {
		t.Fatalf("u1 got %+v", m)
	}
	f.hub.PublishUser("u2", ServerMessage{Type: MsgSettings, Version: 9})
	if m := read(t, b); m.Version != 9 {
		t.Fatalf("u2 got %+v (u1's message leaked?)", m)
	}
}

func TestOversizedAuctionIDIsNotEchoed(t *testing.T) {
	f := newFixture(t, Options{}, nil)
	c := f.mustDial(t, "u1")
	send(t, c, ClientMessage{Type: MsgSubscribe, AuctionID: strings.Repeat("a", 10<<10)})
	if m := read(t, c); m.Type != MsgError || m.Code != "bad_request" || m.AuctionID != "" {
		t.Fatalf("got type=%s code=%s auctionId len %d, want bad_request without the id", m.Type, m.Code, len(m.AuctionID))
	}
}

// TestSurvivesServerTimeouts: the server's Read/WriteTimeout must not close an idle socket
// (docs/architecture/README.md item 3 asks for exactly this test).
func TestSurvivesServerTimeouts(t *testing.T) {
	f := newFixture(t, Options{PingInterval: 100 * time.Millisecond}, func(s *http.Server) {
		s.ReadTimeout = 200 * time.Millisecond
		s.WriteTimeout = 200 * time.Millisecond
	})
	c := f.mustDial(t, "u1")
	send(t, c, ClientMessage{Type: MsgSubscribe, AuctionID: "auction-1"})
	read(t, c)

	// coder/websocket answers pings only while a Read is pending, so keep one running.
	got := make(chan ServerMessage, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, data, err := c.Read(ctx)
		if err == nil {
			var m ServerMessage
			_ = json.Unmarshal(data, &m)
			got <- m
		}
		close(got)
	}()
	time.Sleep(700 * time.Millisecond) // > 3 × the server timeouts
	f.feed.publish("auction-1", eventsFrame(1))
	if m, ok := <-got; !ok || m.Type != MsgEvents {
		t.Fatalf("socket did not survive idle time past the server timeouts (got %+v, ok=%v)", m, ok)
	}
}

func TestSlowConsumerIsClosedWithResync(t *testing.T) {
	f := newFixture(t, Options{SendQueue: 2}, nil)
	c := f.mustDial(t, "u1")
	send(t, c, ClientMessage{Type: MsgSubscribe, AuctionID: "auction-1"})
	read(t, c)

	big := []byte(`{"type":"events","events":[],"pad":"` + strings.Repeat("x", 256<<10) + `"}`)
	for range 200 { // ~50 MB: far more than the socket buffers hold
		f.feed.publish("auction-1", big)
	}
	if code, _ := readUntilClosed(t, c); code != CloseResync {
		t.Fatalf("close code = %d, want %d (resync)", code, CloseResync)
	}
}

func TestDrainClosesWith1012AndRefusesNewSockets(t *testing.T) {
	f := newFixture(t, Options{MaxReconnectHint: 3 * time.Second}, nil)
	c := f.mustDial(t, "u1")

	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		done <- f.hub.Drain(ctx)
	}()
	code, reason := readUntilClosed(t, c)
	if code != CloseServiceRestart {
		t.Fatalf("close code = %d, want 1012", code)
	}
	var r CloseReason
	if err := json.Unmarshal([]byte(reason), &r); err != nil || r.ReconnectInMs < 0 || r.ReconnectInMs >= 3000 {
		t.Fatalf("reason %q: want JSON with reconnectInMs in [0, 3000)", reason)
	}
	if err := <-done; err != nil {
		t.Fatalf("Drain: %v", err)
	}
	if _, resp, err := f.dial(t, "u2"); err == nil || resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("dial while draining: err=%v resp=%v, want 503", err, resp)
	}
	if n := f.hub.Conns(); n != 0 {
		t.Fatalf("%d sockets left after drain", n)
	}
}

// TestDrainTimeoutReturnsPromptly: clients that never answer the close frame must not hold
// Drain (or the hub lock) past its deadline; their sockets are torn down once it expires.
func TestDrainTimeoutReturnsPromptly(t *testing.T) {
	f := newFixture(t, Options{}, nil)
	for range 3 {
		f.mustDial(t, "u1") // after hello, never read again: the close reply never comes
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := f.hub.Drain(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Drain = %v, want deadline exceeded", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("Drain took %v after a 200ms deadline", d)
	}
	// Well under the library's 5 s close-handshake timeout.
	eventually(t, "sockets to close after the drain deadline", func() bool { return f.hub.Conns() == 0 })
}

func TestPerIPLimit(t *testing.T) {
	f := newFixture(t, Options{MaxPerIP: 1}, nil)
	f.mustDial(t, "u1")
	_, resp, err := f.dial(t, "u1")
	if err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second socket from one IP: err=%v resp=%v, want 429", err, resp)
	}
	if code := errorCode(t, resp); code != "rate_limited" {
		t.Errorf("code = %q, want rate_limited", code)
	}
}

func TestMaxConnsIs503Unavailable(t *testing.T) {
	f := newFixture(t, Options{MaxConns: 1}, nil)
	f.mustDial(t, "u1")
	_, resp, err := f.dial(t, "u2")
	if err == nil || resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("socket over MaxConns: err=%v resp=%v, want 503", err, resp)
	}
	if code := errorCode(t, resp); code != "unavailable" {
		t.Errorf("code = %q, want unavailable", code)
	}
}

// TestReserveCountsPendingUpgrades: reservations not yet registered count towards
// MaxConns, so concurrent upgrades cannot overshoot it.
func TestReserveCountsPendingUpgrades(t *testing.T) {
	h := NewHub(quiet, testAuth, nil, Options{MaxConns: 3, MaxPerIP: 100})
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Go(func() {
			if h.reserve(ipKey(netip.AddrFrom4([4]byte{198, 51, 100, byte(i)})), "") == 0 {
				ok.Add(1)
			}
		})
	}
	wg.Wait()
	if n := ok.Load(); n != 3 {
		t.Fatalf("%d concurrent reservations succeeded, want MaxConns = 3", n)
	}
	h.release(ipKey(netip.MustParseAddr("198.51.100.0")), "")
	if h.reserve(ipKey(netip.MustParseAddr("203.0.113.1")), "") != 0 {
		t.Error("a released reservation did not free its slot")
	}
}

// TestPerIPGroupsIPv6By64: one subscriber usually holds a whole /64, so per-address
// counting would let it take every slot.
func TestPerIPGroupsIPv6By64(t *testing.T) {
	h := NewHub(quiet, testAuth, nil, Options{MaxPerIP: 1})
	mustReserve := func(addr string, want int) {
		t.Helper()
		if got := h.reserve(ipKey(netip.MustParseAddr(addr)), ""); got != want {
			t.Errorf("reserve(%s) = %d, want %d", addr, got, want)
		}
	}
	mustReserve("2001:db8:1:2::1", 0)
	mustReserve("2001:db8:1:2:ffff::9", http.StatusTooManyRequests) // same /64
	mustReserve("2001:db8:1:3::1", 0)                               // next /64
	mustReserve("203.0.113.7", 0)
	mustReserve("::ffff:203.0.113.7", http.StatusTooManyRequests) // v4-mapped is the same client
	mustReserve("203.0.113.8", 0)
}

func TestTrailingJSONClosesWithPolicy(t *testing.T) {
	for _, frame := range []string{
		`{"type":"unsubscribe","auctionId":"x"}}`,
		`{"type":"unsubscribe","auctionId":"x"}]`,
		`{"type":"unsubscribe"} {"type":"unsubscribe"}`,
	} {
		f := newFixture(t, Options{}, nil)
		c := f.mustDial(t, "u1")
		_ = c.Write(context.Background(), websocket.MessageText, []byte(frame))
		if code, _ := readUntilClosed(t, c); code != ClosePolicy {
			t.Errorf("%s: close code = %d, want %d", frame, code, ClosePolicy)
		}
	}
}

func TestMessageFloodClosesWithPolicy(t *testing.T) {
	f := newFixture(t, Options{MessageRate: 1, MessageBurst: 3}, nil)
	c := f.mustDial(t, "u1")
	go func() {
		for range 20 {
			data, _ := json.Marshal(ClientMessage{Type: MsgUnsubscribe, AuctionID: "x"})
			if c.Write(context.Background(), websocket.MessageText, data) != nil {
				return
			}
		}
	}()
	if code, _ := readUntilClosed(t, c); code != ClosePolicy {
		t.Fatalf("close code = %d, want %d", code, ClosePolicy)
	}
}

func TestMalformedMessageClosesWithPolicy(t *testing.T) {
	f := newFixture(t, Options{}, nil)
	c := f.mustDial(t, "u1")
	_ = c.Write(context.Background(), websocket.MessageText, []byte(`{"type":"subscribe","admin":true}`))
	if code, _ := readUntilClosed(t, c); code != ClosePolicy {
		t.Fatalf("close code = %d, want %d", code, ClosePolicy)
	}
}

func TestCloseSessionClosesOnlyThatSession(t *testing.T) {
	f := newFixture(t, Options{}, nil)
	dial := func(session string) *websocket.Conn {
		c, _, err := f.dialHeader(t, http.Header{"X-Test-User": {"u1"}, "X-Test-Session": {session}, "Origin": {f.origin}})
		if err != nil {
			t.Fatal(err)
		}
		return mustHello(t, c)
	}
	a, b := dial("s1"), dial("s2")
	f.hub.CloseSession("s1", CloseUnauthorized, "logged out")
	f.hub.CloseSession("", CloseUnauthorized, "logged out") // no-op, never "every socket without a session"
	if code, _ := readUntilClosed(t, a); code != CloseUnauthorized {
		t.Fatalf("s1 close code = %d, want 4401", code)
	}
	send(t, b, ClientMessage{Type: MsgSubscribe, AuctionID: "auction-1"})
	if m := read(t, b); m.Type != MsgSnapshot {
		t.Fatalf("same user's other session affected by CloseSession(s1): %+v", m)
	}
}

func TestCloseUser(t *testing.T) {
	f := newFixture(t, Options{}, nil)
	a := f.mustDial(t, "u1")
	b := f.mustDial(t, "u2")
	f.hub.CloseUser("u1", CloseForbidden, "permission revoked")
	if code, _ := readUntilClosed(t, a); code != CloseForbidden {
		t.Fatalf("u1 close code = %d, want 4403", code)
	}
	send(t, b, ClientMessage{Type: MsgSubscribe, AuctionID: "auction-1"})
	if m := read(t, b); m.Type != MsgSnapshot {
		t.Fatalf("u2 affected by CloseUser(u1): %+v", m)
	}
}

// TestSendQueueIsBoundedByBytes: a client that does not read is closed with 4008 once the
// bytes waiting for it pass SendQueueBytes, long before the count bound.
func TestSendQueueIsBoundedByBytes(t *testing.T) {
	f := newFixture(t, Options{SendQueue: 10_000, SendQueueBytes: 1 << 20}, nil)
	c := f.mustDial(t, "u1")
	send(t, c, ClientMessage{Type: MsgSubscribe, AuctionID: "auction-1"})
	read(t, c)
	frame := []byte(`{"type":"events","events":[],"pad":"` + strings.Repeat("x", 256<<10) + `"}`)
	for range 200 { // 50 MB offered, 1 MiB allowed to wait
		f.feed.publish("auction-1", frame)
	}
	if code, _ := readUntilClosed(t, c); code != CloseResync {
		t.Fatalf("close code = %d, want %d", code, CloseResync)
	}
}

// TestOversizedFrameIntoEmptyQueue: one frame larger than the byte bound still goes out.
func TestOversizedFrameIntoEmptyQueue(t *testing.T) {
	f := newFixture(t, Options{SendQueueBytes: 1 << 10}, nil)
	c := f.mustDial(t, "u1")
	send(t, c, ClientMessage{Type: MsgSubscribe, AuctionID: "auction-1"})
	read(t, c)
	f.feed.publish("auction-1", []byte(`{"type":"events","events":[],"pad":"`+strings.Repeat("x", 4<<10)+`"}`))
	if m := read(t, c); m.Type != MsgEvents {
		t.Fatalf("got %+v", m)
	}
}

// TestSubscribesAreRateLimited: each subscribe may build a snapshot, so a socket gets a
// small budget; refused subscribes count too.
func TestSubscribesAreRateLimited(t *testing.T) {
	f := newFixture(t, Options{SubscribeRate: 0.001, SubscribeBurst: 3}, nil)
	c := f.mustDial(t, "u1")
	for i := range 3 {
		id := "auction-1"
		if i == 1 {
			id = "missing" // a failed subscribe uses the budget as well
		}
		send(t, c, ClientMessage{Type: MsgSubscribe, AuctionID: id})
		read(t, c)
	}
	send(t, c, ClientMessage{Type: MsgSubscribe, AuctionID: "auction-1"})
	if m := read(t, c); m.Type != MsgError || m.Code != ErrCodeRateLimited {
		t.Fatalf("fourth subscribe: %+v", m)
	}
	if n := f.feed.count("auction-1"); n != 1 {
		t.Fatalf("%d subscriptions", n)
	}
}

// TestPerUserSocketCap: one account cannot take every slot from many addresses.
func TestPerUserSocketCap(t *testing.T) {
	h := NewHub(quiet, testAuth, nil, Options{MaxPerUser: 2, MaxPerIP: 100})
	for i, want := range []int{0, 0, http.StatusTooManyRequests} {
		ip := ipKey(netip.AddrFrom4([4]byte{198, 51, 100, byte(i)}))
		if got := h.reserve(ip, "u1"); got != want {
			t.Fatalf("socket %d of u1: %d, want %d", i, got, want)
		}
	}
	if got := h.reserve(ipKey(netip.MustParseAddr("203.0.113.9")), "u2"); got != 0 {
		t.Fatalf("another user is affected: %d", got)
	}
	h.release(ipKey(netip.AddrFrom4([4]byte{198, 51, 100, 0})), "u1")
	if got := h.reserve(ipKey(netip.MustParseAddr("203.0.113.10")), "u1"); got != 0 {
		t.Fatalf("a released slot was not given back: %d", got)
	}

	f := newFixture(t, Options{MaxPerUser: 1}, nil)
	f.mustDial(t, "u1")
	if _, resp, err := f.dial(t, "u1"); err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("second socket of u1: err=%v resp=%v, want 429 with Retry-After", err, resp)
	}
}

// TestSocketClosesWhenItsSessionEnds: the session is re-checked on every ping; an ended
// session closes the socket with 4401, a store outage does not.
func TestSocketClosesWhenItsSessionEnds(t *testing.T) {
	var state atomic.Int32 // 0 valid, 1 store down, 2 ended
	auth := func(r *http.Request) (Principal, error) {
		p, err := testAuth(r)
		p.Valid = func(context.Context) error {
			switch state.Load() {
			case 1:
				return errors.New("connection refused")
			case 2:
				return ErrUnauthenticated
			}
			return nil
		}
		return p, err
	}
	srv := httptest.NewUnstartedServer(nil)
	origin := "http://" + srv.Listener.Addr().String()
	hub := NewHub(quiet, auth, newTestFeed(), Options{AllowedOrigins: []string{origin}, PingInterval: 50 * time.Millisecond})
	srv.Config.Handler = httpx.Chain(hub, httpx.RealIP(nil, nil, ""))
	srv.Start()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = hub.Drain(ctx)
		srv.Close()
	})
	f := &fixture{hub: hub, srv: srv, url: "ws" + strings.TrimPrefix(srv.URL, "http"), origin: origin}
	c := f.mustDial(t, "u1")

	// Keep a read pending (pongs need it) and record how the socket ends.
	closed := make(chan websocket.StatusCode, 1)
	go func() {
		code, _ := readUntilClosed(t, c)
		closed <- code
	}()
	state.Store(1)
	select {
	case code := <-closed:
		t.Fatalf("socket closed (%d) while the session store was down", code)
	case <-time.After(300 * time.Millisecond):
	}
	state.Store(2)
	select {
	case code := <-closed:
		if code != CloseUnauthorized {
			t.Fatalf("close code = %d, want 4401", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("socket outlived its session")
	}
}

// M1 review L12: a large frame (a snapshot) is not refused just because a small frame such
// as hello is still queued.
func TestOversizedFrameBehindASmallOne(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &conn{hub: &Hub{opts: Options{SendQueueBytes: 1 << 10}}, send: make(chan []byte, 4), ctx: ctx, cancel: cancel}
	c.enqueue(make([]byte, 65))     // hello
	c.enqueue(make([]byte, 64<<10)) // a snapshot far above the 1 KiB budget
	if c.closing.Load() || len(c.send) != 2 {
		t.Fatalf("closing %v, %d queued; want both frames queued", c.closing.Load(), len(c.send))
	}
}

// Realtime nit: a negative afterSeq gets its own message, with the auction id.
func TestNegativeAfterSeqIsNamed(t *testing.T) {
	f := newFixture(t, Options{}, nil)
	c := f.mustDial(t, "u1")
	send(t, c, ClientMessage{Type: MsgSubscribe, AuctionID: "auction-1", AfterSeq: -1})
	if m := read(t, c); m.Type != MsgError || m.Code != ErrCodeBadRequest || m.AuctionID != "auction-1" || !strings.Contains(m.Message, "afterSeq") {
		t.Fatalf("got %+v", m)
	}
}

// Missing tests of the M1 review: the subscription cap per socket, binary frames and a
// client that stops answering pings.
func TestMaxSubscriptionsPerSocket(t *testing.T) {
	f := newFixture(t, Options{MaxSubscriptions: 1}, nil)
	c := f.mustDial(t, "owner")
	send(t, c, ClientMessage{Type: MsgSubscribe, AuctionID: "auction-1"})
	if m := read(t, c); m.Type != MsgSnapshot {
		t.Fatalf("first subscribe: %+v", m)
	}
	send(t, c, ClientMessage{Type: MsgSubscribe, AuctionID: "secret"})
	if m := read(t, c); m.Type != MsgError || m.Code != ErrCodeRateLimited || m.AuctionID != "secret" {
		t.Fatalf("second subscription: %+v", m)
	}
	// Re-subscribing to the same auction replaces it and is not refused.
	send(t, c, ClientMessage{Type: MsgSubscribe, AuctionID: "auction-1", AfterSeq: 1})
	if m := read(t, c); m.Type != MsgSnapshot {
		t.Fatalf("resubscribe: %+v", m)
	}
}

// A subscription the feed ended (its reader lost access) no longer counts against
// MaxSubscriptions; an Ended for a subscription the client has since replaced does not
// remove the new one; an Ended before Subscribe returns keeps the subscription out.
func TestEndedSubscriptionIsForgotten(t *testing.T) {
	f := newFixture(t, Options{MaxSubscriptions: 1}, nil)
	c := f.mustDial(t, "owner")
	subscribe := func(id, wantType, wantCode string) {
		t.Helper()
		send(t, c, ClientMessage{Type: MsgSubscribe, AuctionID: id})
		if m := read(t, c); m.Type != wantType || m.Code != wantCode || m.AuctionID != id {
			t.Fatalf("subscribe %s: got %+v, want %s %s", id, m, wantType, wantCode)
		}
	}
	subscribe("auction-1", MsgSnapshot, "")
	f.feed.end("auction-1")
	subscribe("secret", MsgSnapshot, "") // the ended one no longer counts

	// The client resubscribes; a late Ended for the replaced subscription keeps the new one.
	old := f.feed.lastSubscriber("secret")
	subscribe("secret", MsgSnapshot, "")
	old.Ended("secret")
	subscribe("auction-1", MsgError, ErrCodeRateLimited) // "secret" still counts

	// Ended while subscribing: the subscription is not kept.
	f.feed.end("secret")
	subscribe("revoked", MsgError, ErrCodeForbidden)
	subscribe("auction-1", MsgSnapshot, "")
}

func TestBinaryFrameClosesWithPolicy(t *testing.T) {
	f := newFixture(t, Options{}, nil)
	c := f.mustDial(t, "u1")
	if err := c.Write(context.Background(), websocket.MessageBinary, []byte(`{"type":"unsubscribe"}`)); err != nil {
		t.Fatal(err)
	}
	if code, reason := readUntilClosed(t, c); code != ClosePolicy || reason != "text frames only" {
		t.Fatalf("close = %d %q", code, reason)
	}
}

func TestUnansweredPingsCloseTheSocket(t *testing.T) {
	f := newFixture(t, Options{PingInterval: 50 * time.Millisecond, WriteTimeout: 200 * time.Millisecond}, nil)
	f.mustDial(t, "u1") // never reads again, so it never answers a ping
	eventually(t, "the socket to be dropped", func() bool {
		f.hub.mu.Lock()
		defer f.hub.mu.Unlock()
		return len(f.hub.conns) == 0
	})
}

// An app-level ping gets a pong (m1-design §6.1 follow-up); an unknown type still gets
// error{bad_request} and keeps the socket open.
func TestPingPongAndUnknownTypesKeepTheSocket(t *testing.T) {
	f := newFixture(t, Options{}, nil)
	c := f.mustDial(t, "u1")
	send(t, c, ClientMessage{Type: MsgPing})
	if m := read(t, c); m.Type != MsgPong {
		t.Fatalf("got %+v, want pong", m)
	}
	send(t, c, ClientMessage{Type: "from-the-future"})
	if m := read(t, c); m.Type != MsgError || m.Code != ErrCodeBadRequest {
		t.Fatalf("got %+v, want error bad_request", m)
	}
	send(t, c, ClientMessage{Type: MsgPing})
	if m := read(t, c); m.Type != MsgPong {
		t.Fatalf("after an unknown type: %+v, want pong", m)
	}
}
