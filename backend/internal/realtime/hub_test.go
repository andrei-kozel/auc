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
	"testing"
	"time"

	"github.com/coder/websocket"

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

func testAuthz(_ context.Context, p Principal, auctionID string) error {
	switch {
	case auctionID == "secret" && p.UserID != "owner":
		return ErrForbidden
	case auctionID == "auction-1" || auctionID == "secret":
		return nil
	}
	return ErrNotFound
}

type fixture struct {
	hub *Hub
	srv *httptest.Server
	url string
}

func newFixture(t *testing.T, opts Options, configure func(*http.Server)) *fixture {
	t.Helper()
	hub := NewHub(quiet, testAuth, testAuthz, opts)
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
	return &fixture{hub: hub, srv: srv, url: "ws" + strings.TrimPrefix(srv.URL, "http")}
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

func TestSubscribePublishAndAuthorization(t *testing.T) {
	f := newFixture(t, Options{}, nil)
	c := f.mustDial(t, "u1")

	send(t, c, ClientMessage{Type: MsgSubscribe, AuctionID: "auction-1"})
	if m := read(t, c); m.Type != MsgSubscribed || m.AuctionID != "auction-1" {
		t.Fatalf("got %+v, want subscribed", m)
	}
	send(t, c, ClientMessage{Type: MsgSubscribe, AuctionID: "secret"})
	if m := read(t, c); m.Type != MsgError || m.Code != "forbidden" {
		t.Fatalf("got %+v, want forbidden", m)
	}
	send(t, c, ClientMessage{Type: MsgSubscribe, AuctionID: "missing"})
	if m := read(t, c); m.Type != MsgError || m.Code != "not_found" {
		t.Fatalf("got %+v, want not_found", m)
	}

	f.hub.Publish("other", 1, json.RawMessage(`{"x":0}`)) // not subscribed: must not arrive
	f.hub.Publish("auction-1", 7, json.RawMessage(`{"type":"LotAdded"}`))
	m := read(t, c)
	if m.Type != MsgEvent || m.Seq != 7 || string(m.Event) != `{"type":"LotAdded"}` {
		t.Fatalf("got %+v, want event seq 7", m)
	}

	send(t, c, ClientMessage{Type: MsgUnsubscribe, AuctionID: "auction-1"})
	time.Sleep(50 * time.Millisecond)
	f.hub.mu.RLock()
	n := len(f.hub.byAuction["auction-1"])
	f.hub.mu.RUnlock()
	if n != 0 {
		t.Fatalf("%d subscribers after unsubscribe", n)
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
	f.hub.Publish("auction-1", 1, json.RawMessage(`{}`))
	if m, ok := <-got; !ok || m.Type != MsgEvent {
		t.Fatalf("socket did not survive idle time past the server timeouts (got %+v, ok=%v)", m, ok)
	}
}

func TestSlowConsumerIsClosedWithResync(t *testing.T) {
	f := newFixture(t, Options{SendQueue: 2}, nil)
	c := f.mustDial(t, "u1")
	send(t, c, ClientMessage{Type: MsgSubscribe, AuctionID: "auction-1"})
	read(t, c)

	big := json.RawMessage(`"` + strings.Repeat("x", 256<<10) + `"`)
	for i := range 200 { // ~50 MB: far more than the socket buffers hold
		f.hub.Publish("auction-1", int64(i+1), big)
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
	if m := read(t, b); m.Type != MsgSubscribed {
		t.Fatalf("u2 affected by CloseUser(u1): %+v", m)
	}
}
