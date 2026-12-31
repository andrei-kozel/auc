package httpx

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestRealIPTrustsHeaderOnlyFromTrustedPeers(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	var got netip.Addr
	var logs bytes.Buffer
	h := RealIP(slog.New(slog.NewJSONHandler(&logs, nil)), trusted, "CF-Connecting-IP")(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = ClientIP(r.Context())
	}))

	cases := []struct {
		peer, header, want string
	}{
		{"10.1.2.3:5555", "203.0.113.7", "203.0.113.7"},        // via our proxy
		{"198.51.100.1:5555", "203.0.113.7", "198.51.100.1"},   // spoofed header from outside
		{"10.1.2.3:5555", "garbage", "10.1.2.3"},               // unparsable header
		{"[::ffff:10.1.2.3]:5555", "", "10.1.2.3"},             // v4-mapped peer
		{"10.1.2.3:5555", "::ffff:203.0.113.7", "203.0.113.7"}, // v4-mapped header
		// A list means the header is misconfigured (X-Forwarded-For style); its leftmost
		// entry is client-controlled, so the peer is used instead.
		{"10.1.2.3:5555", "6.6.6.6, 203.0.113.7", "10.1.2.3"},
		{"10.1.2.3:5555", "6.6.6.6,203.0.113.7", "10.1.2.3"},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.peer
		if c.header != "" {
			r.Header.Set("CF-Connecting-IP", c.header)
		}
		h.ServeHTTP(httptest.NewRecorder(), r)
		if got.String() != c.want {
			t.Errorf("peer %s header %q: ClientIP = %s, want %s", c.peer, c.header, got, c.want)
		}
	}
	if n := strings.Count(logs.String(), "client IP header holds a list"); n != 1 {
		t.Errorf("misconfiguration warned %d times, want once (rate limited):\n%s", n, logs.String())
	}
}

func TestTruncateIP(t *testing.T) {
	if got := TruncateIP(netip.MustParseAddr("203.0.113.77")); got != "203.0.113.0/24" {
		t.Errorf("v4 = %s", got)
	}
	if got := TruncateIP(netip.MustParseAddr("2001:db8:1234:5678::1")); got != "2001:db8:1234::/48" {
		t.Errorf("v6 = %s", got)
	}
	if got := TruncateIP(netip.MustParseAddr("::ffff:203.0.113.77")); got != "203.0.113.0/24" {
		t.Errorf("v4-mapped = %s", got)
	}
}

func TestAccessLogNeverLogsQueryOrTokens(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/invites/{token}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	h := Chain(mux, WithRequestID, RealIP(nil, nil, ""), AccessLog(logger, AccessLogOptions{}))

	secret := "s3cr3tTokenValue_abcdefghijklmnopqrstuvwxyz"
	for _, target := range []string{
		"/api/v1/invites/" + secret,                   // matched route: pattern is logged
		"/unknown/" + secret,                          // unmatched: path redacted
		"/api/v1/auth/twitch/callback?code=" + secret, // query string never logged
	} {
		r := httptest.NewRequest("GET", target, nil)
		r.RemoteAddr = "203.0.113.77:1234"
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
	out := buf.String()
	if strings.Contains(out, secret) {
		t.Fatalf("log contains the token:\n%s", out)
	}
	if strings.Contains(out, "203.0.113.77") || !strings.Contains(out, "203.0.113.0/24") {
		t.Errorf("IP not truncated:\n%s", out)
	}
	if !strings.Contains(out, "GET /api/v1/invites/{token}") {
		t.Errorf("route pattern missing:\n%s", out)
	}
}

// TestAccessLogUnmatchedPathIsNotLogged: an unmatched path is client-chosen and unbounded,
// so only a fixed placeholder is logged, and the method is bounded too.
func TestAccessLogUnmatchedPathIsNotLogged(t *testing.T) {
	var buf bytes.Buffer
	h := AccessLog(slog.New(slog.NewJSONHandler(&buf, nil)), AccessLogOptions{})(http.NotFoundHandler())
	long := "/" + strings.Repeat("a/", 4000)
	r := httptest.NewRequest("GET", long, nil)
	h.ServeHTTP(httptest.NewRecorder(), r)
	r = httptest.NewRequest("GET", "/x", nil)
	r.Method = strings.Repeat("M", 1000)
	h.ServeHTTP(httptest.NewRecorder(), r)
	out := buf.String()
	if strings.Contains(out, "a/a/") || strings.Contains(out, "MMMM") {
		t.Fatalf("raw path or method logged:\n%.300s", out)
	}
	if !strings.Contains(out, `"route":"GET <unmatched>"`) || !strings.Contains(out, `"route":"OTHER <unmatched>"`) {
		t.Errorf("placeholder missing:\n%s", out)
	}
}

func TestAccessLogSamplesSuccessesButKeepsErrors(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	status := 200
	h := AccessLog(logger, AccessLogOptions{SampleEvery: 10})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	for range 20 {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	}
	if n := strings.Count(buf.String(), "\n"); n != 2 {
		t.Errorf("logged %d of 20 successes, want 2", n)
	}
	buf.Reset()
	status = 500
	for range 3 {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	}
	if n := strings.Count(buf.String(), "\n"); n != 3 {
		t.Errorf("logged %d of 3 errors, want 3", n)
	}
}

func TestSameOrigin(t *testing.T) {
	h := SameOrigin([]string{"https://auc.example"})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	cases := []struct {
		method, origin, ctype, body string
		want                        int
	}{
		{"GET", "", "", "", 204},
		{"POST", "https://auc.example", "application/json", "{}", 204},
		{"POST", "https://auc.example", "application/json; charset=utf-8", "{}", 204},
		{"POST", "https://auc.example", "", "", 204}, // no body at all (logout)
		{"POST", "", "application/json", "{}", 403},
		{"POST", "https://evil.example", "application/json", "{}", 403},
		{"POST", "null", "application/json", "{}", 403},
		{"POST", "https://auc.example", "text/plain", "{}", 415},
		{"DELETE", "https://evil.example", "", "", 403},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, "/", strings.NewReader(c.body))
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		if c.ctype != "" {
			r.Header.Set("Content-Type", c.ctype)
		}
		if c.body == "" {
			r.ContentLength = 0
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != c.want {
			t.Errorf("%s origin=%q type=%q: status %d, want %d", c.method, c.origin, c.ctype, rec.Code, c.want)
		}
	}
}

func TestRecoverReturns500(t *testing.T) {
	var buf bytes.Buffer
	h := Recover(slog.New(slog.NewJSONHandler(&buf, nil)))(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), `"internal"`) {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(buf.String(), "boom") {
		t.Error("panic not logged")
	}
	if !strings.Contains(buf.String(), `"stack":"goroutine`) {
		t.Errorf("panic logged without a stack trace:\n%s", buf.String())
	}
}

func TestIPLimiter(t *testing.T) {
	l := NewIPLimiter(1, 2)
	now := time.Unix(0, 0)
	a := netip.MustParseAddr("203.0.113.1")
	for i := range 2 {
		if ok, _ := l.Allow(a, now); !ok {
			t.Fatalf("request %d within burst refused", i)
		}
	}
	ok, wait := l.Allow(a, now)
	if ok || wait <= 0 {
		t.Fatalf("third request: ok=%v wait=%v, want refused with a wait", ok, wait)
	}
	if ok, _ := l.Allow(netip.MustParseAddr("203.0.113.2"), now); !ok {
		t.Error("another client shares the bucket")
	}
	// Two addresses in one IPv6 /64 share a bucket.
	v6a, v6b := netip.MustParseAddr("2001:db8::1"), netip.MustParseAddr("2001:db8::2")
	l.Allow(v6a, now)
	l.Allow(v6a, now)
	if ok, _ := l.Allow(v6b, now); ok {
		t.Error("IPv6 /64 not grouped")
	}
	if ok, _ := l.Allow(a, now.Add(1100*time.Millisecond)); !ok {
		t.Error("bucket did not refill")
	}
	l.evict(now.Add(10 * time.Minute))
	if len(l.buckets) != 0 {
		t.Errorf("%d buckets left after eviction", len(l.buckets))
	}
}

func TestIPLimiterBurstIsAtLeastOne(t *testing.T) {
	l := NewIPLimiter(0.2, 0) // e.g. RATE_*_PER_IP=0.2 with a truncated burst
	if ok, _ := l.Allow(netip.MustParseAddr("203.0.113.1"), time.Unix(0, 0)); !ok {
		t.Fatal("first request refused: burst 0 was not raised to 1")
	}
}

// TestIPLimiterFullTableAdmitsNewClients: at maxKeys a new client makes room instead of
// being refused, so a flood of addresses cannot lock everyone else out.
func TestIPLimiterFullTableAdmitsNewClients(t *testing.T) {
	l := NewIPLimiter(1, 1)
	l.maxKeys = 4
	now := time.Unix(1000, 0)
	for i := range 4 {
		l.Allow(netip.AddrFrom4([4]byte{198, 51, 100, byte(i)}), now.Add(time.Duration(i)*time.Second))
	}
	later := now.Add(10 * time.Second) // nobody idle yet: the least recently seen goes
	if ok, _ := l.Allow(netip.MustParseAddr("203.0.113.9"), later); !ok {
		t.Fatal("new client refused at maxKeys")
	}
	if len(l.buckets) != 4 {
		t.Errorf("%d buckets, want 4 (maxKeys)", len(l.buckets))
	}
	if _, ok := l.buckets[limitKey(netip.AddrFrom4([4]byte{198, 51, 100, 0}))]; ok {
		t.Error("the oldest entry was not the one evicted")
	}
	// Idle entries are all dropped when room is needed.
	idle := later.Add(10 * time.Minute)
	if ok, _ := l.Allow(netip.MustParseAddr("203.0.113.10"), idle); !ok {
		t.Fatal("new client refused")
	}
	if len(l.buckets) != 1 {
		t.Errorf("%d buckets after idle eviction, want 1", len(l.buckets))
	}
}

func TestRateLimitAnswers429WithRetryAfter(t *testing.T) {
	l := NewIPLimiter(0.5, 1) // one request, then one every 2 s
	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }), RealIP(nil, nil, ""), RateLimit(l))
	do := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = "203.0.113.5:1234"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	if rec := do(); rec.Code != 204 {
		t.Fatalf("first request: %d", rec.Code)
	}
	rec := do()
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), `"rate_limited"`) {
		t.Fatalf("second request: %d %s, want 429 rate_limited", rec.Code, rec.Body)
	}
	if ra := rec.Header().Get("Retry-After"); ra != "2" {
		t.Errorf("Retry-After = %q, want the wait in whole seconds (2)", ra)
	}
}

func TestDecodeJSONStrict(t *testing.T) {
	var v struct{ Handle string }
	for body, wantErr := range map[string]bool{
		`{"Handle":"x"}`:            false,
		`{"Handle":"x"}` + "\n":     false,
		`{"Handle":"x","admin":1}`:  true,
		`{"Handle":"x"} {"more":1}`: true,
		`{"Handle":"x"}}`:           true, // dec.More() alone misses these
		`{"Handle":"x"}]`:           true,
		`not json`:                  true,
	} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		if err := DecodeJSON(r, &v); (err != nil) != wantErr {
			t.Errorf("DecodeJSON(%s) err = %v, wantErr %v", body, err, wantErr)
		}
	}
}

func TestDecodeErrorMapsBodyLimitTo413(t *testing.T) {
	var v struct{ Handle string }
	for _, c := range []struct {
		body string
		want int
	}{
		{`{"Handle":"` + strings.Repeat("x", 100) + `"}`, http.StatusRequestEntityTooLarge},
		{`{"Handle":"x"}` + strings.Repeat(" ", 100), http.StatusRequestEntityTooLarge}, // over the limit after the value
		{`{"Handle":1}`, http.StatusBadRequest},
	} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(c.body))
		rec := httptest.NewRecorder()
		r.Body = http.MaxBytesReader(rec, r.Body, 32)
		err := DecodeJSON(r, &v)
		if err == nil {
			t.Fatalf("%.20s...: no error", c.body)
		}
		if got := DecodeErrorStatus(err); got != c.want {
			t.Errorf("%.20s...: status %d, want %d (err %v)", c.body, got, c.want, err)
		}
		WriteDecodeError(rec, err)
		if rec.Code != c.want {
			t.Errorf("WriteDecodeError wrote %d, want %d", rec.Code, c.want)
		}
	}
}

// TestAccessLogNamesNestedRoute: behind middleware that copies the request, the outer mux
// only knows its prefix; InnerRoute makes the log name the route that really matched.
func TestAccessLogNamesNestedRoute(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	inner := http.NewServeMux()
	inner.HandleFunc("POST /api/v1/auctions/{id}/commands", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	copyCtx := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey(99), 1)))
		})
	}
	root := http.NewServeMux()
	root.Handle("/api/v1/", Chain(InnerRoute(inner), copyCtx))
	h := Chain(root, AccessLog(logger, AccessLogOptions{}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/api/v1/auctions/abc/commands", nil))
	if out := buf.String(); !strings.Contains(out, `"route":"POST /api/v1/auctions/{id}/commands"`) {
		t.Fatalf("nested route not logged:\n%s", out)
	}
}

// M1 review L4: a header sent on two lines is not one address a proxy wrote.
func TestRealIPRefusesMultiLineHeader(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	var got netip.Addr
	h := RealIP(nil, trusted, "CF-Connecting-IP")(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = ClientIP(r.Context())
	}))
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.1.2.3:5555"
	r.Header.Add("CF-Connecting-IP", "6.6.6.6")
	r.Header.Add("CF-Connecting-IP", "203.0.113.7")
	h.ServeHTTP(httptest.NewRecorder(), r)
	if got.String() != "10.1.2.3" {
		t.Fatalf("two header lines: ClientIP = %s, want the peer", got)
	}
}

// M1 review L5: a panic inside a nested mux is logged (access log and panic line) under the
// inner route.
func TestPanicInNestedRouteKeepsTheRoute(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	inner := http.NewServeMux()
	inner.HandleFunc("POST /api/v1/auctions/{id}/commands", func(http.ResponseWriter, *http.Request) { panic("boom") })
	root := http.NewServeMux()
	root.Handle("/api/v1/", InnerRoute(inner))
	h := Chain(root, AccessLog(logger, AccessLogOptions{}), Recover(logger))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/auctions/abc/commands", nil))
	if rec.Code != 500 {
		t.Fatalf("status %d", rec.Code)
	}
	if n := strings.Count(buf.String(), `"route":"POST /api/v1/auctions/{id}/commands"`); n != 2 {
		t.Fatalf("inner route logged %d times, want 2 (panic + access log):\n%s", n, buf.String())
	}
}

type failingHijacker struct{ http.ResponseWriter }

func (failingHijacker) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, errors.New("no")
}

// Nit: a failed hijack does not mark the request as upgraded.
func TestStatusRecorderHijackFailure(t *testing.T) {
	s := &statusRecorder{ResponseWriter: failingHijacker{httptest.NewRecorder()}}
	if _, _, err := s.Hijack(); err == nil || s.hijacked {
		t.Fatalf("err %v, hijacked %v", err, s.hijacked)
	}
}

func TestValidText(t *testing.T) {
	h := ValidText(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for target, want := range map[string]int{
		"/a?q=%D0%B2%D0%B5%D0%B4%D1%8C%D0%BC%D0%B0%D0%BA+3": 204, "/a?q=100%": 204, "/%40name": 204,
		"/a?q=a%00": 400, "/a%00": 400, "/a?q=%ff": 400,
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", target, nil))
		if rec.Code != want {
			t.Errorf("%s: %d, want %d", target, rec.Code, want)
		}
	}
}
