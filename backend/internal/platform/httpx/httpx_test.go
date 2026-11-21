package httpx

import (
	"bytes"
	"log/slog"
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
	h := RealIP(trusted, "CF-Connecting-IP")(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = ClientIP(r.Context())
	}))

	cases := []struct {
		peer, header, want string
	}{
		{"10.1.2.3:5555", "203.0.113.7", "203.0.113.7"},      // via our proxy
		{"198.51.100.1:5555", "203.0.113.7", "198.51.100.1"}, // spoofed header from outside
		{"10.1.2.3:5555", "garbage", "10.1.2.3"},             // unparsable header
		{"[::ffff:10.1.2.3]:5555", "", "10.1.2.3"},           // v4-mapped peer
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
}

func TestTruncateIP(t *testing.T) {
	if got := TruncateIP(netip.MustParseAddr("203.0.113.77")); got != "203.0.113.0/24" {
		t.Errorf("v4 = %s", got)
	}
	if got := TruncateIP(netip.MustParseAddr("2001:db8:1234:5678::1")); got != "2001:db8:1234::/48" {
		t.Errorf("v6 = %s", got)
	}
}

func TestAccessLogNeverLogsQueryOrTokens(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/invites/{token}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	h := Chain(mux, WithRequestID, RealIP(nil, ""), AccessLog(logger, AccessLogOptions{}))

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

func TestDecodeJSONStrict(t *testing.T) {
	var v struct{ Handle string }
	for body, wantErr := range map[string]bool{
		`{"Handle":"x"}`:            false,
		`{"Handle":"x","admin":1}`:  true,
		`{"Handle":"x"} {"more":1}`: true,
		`not json`:                  true,
	} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		if err := DecodeJSON(r, &v); (err != nil) != wantErr {
			t.Errorf("DecodeJSON(%s) err = %v, wantErr %v", body, err, wantErr)
		}
	}
}
