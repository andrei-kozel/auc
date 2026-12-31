package httpx

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"time"
)

// StatusClientClosedRequest is logged and counted when a request fails because the browser
// went away (the number nginx uses). It is never sent.
const StatusClientClosedRequest = 499

// AccessLogOptions tune AccessLog.
type AccessLogOptions struct {
	// SampleEvery logs one in N successful requests (errors are always logged). 0 or 1 logs
	// all. Public routes are sampled; they can be very busy.
	SampleEvery uint64
	// OnDone, when set, receives every finished request (metrics).
	OnDone func(r *http.Request, status int, d time.Duration)
}

// shedSampleEvery: requests refused on purpose under load (Shed) are logged one in N, at
// warn level. A burst sheds hundreds at once, and the metrics count each of them.
const shedSampleEvery = 100

// Shed marks a request refused on purpose to protect the process (an in-flight cap, a
// per-key bucket): the access log writes it at warn level, sampled, not as an error. The
// caller still answers it (503 or 429 with Retry-After).
func Shed(r *http.Request) {
	if flag, ok := r.Context().Value(keyShed).(*atomic.Bool); ok {
		flag.Store(true)
	}
}

// unmatchedRoute is logged for a request no route pattern matched. The raw path is never
// logged: it is client-chosen, up to the header limit long, and may carry tokens.
const unmatchedRoute = "<unmatched>"

// AccessLog writes one line per request. It logs the route pattern ("GET /api/v1/me"),
// never the raw path or query string, so tokens in URLs never reach the logs; IPs are
// truncated (ADR-0013).
func AccessLog(logger *slog.Logger, opts AccessLogOptions) Middleware {
	var n, shed atomic.Uint64
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &statusRecorder{ResponseWriter: w}
			inner := new(string)
			shedFlag := new(atomic.Bool)
			ctx := context.WithValue(r.Context(), keyRoute, inner)
			r = r.WithContext(context.WithValue(ctx, keyShed, shedFlag))
			next.ServeHTTP(rec, r)
			d := time.Since(start)
			status := rec.statusCode()
			if status >= 500 && errors.Is(r.Context().Err(), context.Canceled) {
				status = StatusClientClosedRequest // nobody was there to answer: not our failure
			}
			if opts.OnDone != nil {
				opts.OnDone(r, status, d)
			}
			if rec.hijacked {
				status = http.StatusSwitchingProtocols
			}
			if status < 400 && opts.SampleEvery > 1 && n.Add(1)%opts.SampleEvery != 0 {
				return
			}
			isShed := shedFlag.Load()
			if isShed && (shed.Add(1)-1)%shedSampleEvery != 0 {
				return
			}
			route := r.Pattern
			if *inner != "" {
				route = *inner // the pattern of a nested mux (see InnerRoute)
			}
			if route == "" {
				route = logMethod(r.Method) + " " + unmatchedRoute
			}
			level := slog.LevelInfo
			switch {
			case isShed:
				level = slog.LevelWarn
			case status >= 500:
				level = slog.LevelError
			}
			logger.LogAttrs(r.Context(), level, "http request",
				slog.String("request_id", RequestID(r.Context())),
				slog.String("route", route),
				slog.Int("status", status),
				slog.Int64("bytes", rec.bytes),
				slog.Float64("duration_ms", float64(d.Microseconds())/1000),
				slog.String("ip", TruncateIP(ClientIP(r.Context()))),
			)
		})
	}
}

// statusRecorder captures the status and size. Unwrap lets http.ResponseController and the
// WebSocket library reach the underlying writer's Hijack, Flush and deadline methods.
type statusRecorder struct {
	http.ResponseWriter
	status   int
	bytes    int64
	hijacked bool
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	n, err := s.ResponseWriter.Write(b)
	s.bytes += int64(n)
	return n, err
}

func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// Hijack is implemented directly (not only via Unwrap) so the recorder knows the connection
// was upgraded.
func (s *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := s.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("httpx: underlying ResponseWriter cannot hijack")
	}
	conn, rw, err := hj.Hijack()
	if err == nil {
		s.hijacked = true
	}
	return conn, rw, err
}

func (s *statusRecorder) statusCode() int {
	if s.status == 0 {
		return http.StatusOK
	}
	return s.status
}

// logMethod bounds the method logged for unmatched requests; any token is a valid method.
func logMethod(m string) string {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodOptions, http.MethodConnect, http.MethodTrace:
		return m
	}
	return "OTHER"
}

// InnerRoute wraps a nested ServeMux so the access log names the route it matched
// ("POST /api/v1/auctions/{id}/commands") instead of the outer mux's prefix pattern.
// Middleware between the two muxes copies the request (WithContext), so the outer
// request never sees the inner pattern by itself.
func InnerRoute(mux http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Deferred, so a panicking handler is still logged under its route (M1 review L5).
		defer func() {
			if holder, ok := r.Context().Value(keyRoute).(*string); ok && r.Pattern != "" {
				*holder = r.Pattern
			}
		}()
		mux.ServeHTTP(w, r) // ServeMux sets r.Pattern on the request it is given
	})
}
