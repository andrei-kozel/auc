package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// testAuth accepts the user named in the X-Test-User header.
func testAuth(r *http.Request) (Principal, error) {
	if u := r.Header.Get("X-Test-User"); u != "" {
		return Principal{UserID: u}, nil
	}
	return Principal{}, errors.New("no session")
}

// testFeed authorises like an engine would and sends a snapshot on subscribe.
type testFeed struct {
	mu   sync.Mutex
	subs map[string]map[*testSub]struct{}
}

type testSub struct {
	s       Subscriber
	removed bool
}

func newTestFeed() *testFeed { return &testFeed{subs: map[string]map[*testSub]struct{}{}} }

func (f *testFeed) Subscribe(_ context.Context, p Principal, auctionID string, afterSeq int64, s Subscriber) (func(), error) {
	switch {
	case auctionID == "secret" && p.UserID != "owner":
		return nil, ErrForbidden
	case auctionID == "busy":
		return nil, ErrBusy
	case auctionID != "auction-1" && auctionID != "secret":
		return nil, ErrNotFound
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	sub := &testSub{s: s}
	if f.subs[auctionID] == nil {
		f.subs[auctionID] = map[*testSub]struct{}{}
	}
	f.subs[auctionID][sub] = struct{}{}
	s.Enqueue(mustJSON(ServerMessage{Type: MsgSnapshot, AuctionID: auctionID, Seq: max(afterSeq, 1), State: &dto.AuctionState{Seq: 1}}))
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		sub.removed = true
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

func (f *testFeed) count(auctionID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.subs[auctionID])
}

func eventsFrame(seq int64) []byte {
	return mustJSON(ServerMessage{Type: MsgEvents, AuctionID: "auction-1", Events: []dto.LiveEvent{{Seq: seq, Type: "LotAdded", Ops: []dto.Op{}}}})
}

type fixture struct {
	feed *testFeed
	hub  *Hub
	srv  *httptest.Server
	url  string
}

func newFixture(t *testing.T, opts Options, configure func(*http.Server)) *fixture {
	t.Helper()
	feed := newTestFeed()
	hub := NewHub(quiet, testAuth, feed, opts)
	h := httpx.Chain(hub, httpx.RealIP(nil, ""))
	srv := httptest.NewUnstartedServer(h)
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
	return &fixture{feed: feed, hub: hub, srv: srv, url: "ws" + strings.TrimPrefix(srv.URL, "http")}
}

func (f *fixture) dial(t *testing.T, user string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	h := http.Header{}
	if user != "" {
		h.Set("X-Test-User", user)
	}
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

func TestRejectsForeignOrigin(t *testing.T) {
	f := newFixture(t, Options{}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	h := http.Header{"X-Test-User": {"u1"}, "Origin": {"https://evil.example"}}
	_, resp, err := websocket.Dial(ctx, f.url, &websocket.DialOptions{HTTPHeader: h})
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("err=%v resp=%v, want 403 for a foreign Origin", err, resp)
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
	waitFor(t, func() bool { return f.feed.count("auction-1") == 0 })

	// Closing the socket cancels its subscriptions.
	send(t, c, ClientMessage{Type: MsgSubscribe, AuctionID: "auction-1"})
	read(t, c)
	_ = c.Close(websocket.StatusNormalClosure, "")
	waitFor(t, func() bool { return f.feed.count("auction-1") == 0 })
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

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in 3 s")
		}
		time.Sleep(10 * time.Millisecond)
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

func TestPerIPLimit(t *testing.T) {
	f := newFixture(t, Options{MaxPerIP: 1}, nil)
	f.mustDial(t, "u1")
	if _, resp, err := f.dial(t, "u1"); err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second socket from one IP: err=%v resp=%v, want 429", err, resp)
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
