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

// AccessLogOptions tune AccessLog.
type AccessLogOptions struct {
	// SampleEvery logs one in N successful requests (errors are always logged). 0 or 1 logs
	// all. Public routes are sampled; they can be very busy.
	SampleEvery uint64
	// OnDone, when set, receives every finished request (metrics).
	OnDone func(r *http.Request, status int, d time.Duration)
}

// unmatchedRoute is logged for a request no route pattern matched. The raw path is never
// logged: it is client-chosen, up to the header limit long, and may carry tokens.
const unmatchedRoute = "<unmatched>"

// AccessLog writes one line per request. It logs the route pattern ("GET /api/v1/me"),
// never the raw path or query string, so tokens in URLs never reach the logs; IPs are
// truncated (ADR-0013).
func AccessLog(logger *slog.Logger, opts AccessLogOptions) Middleware {
	var n atomic.Uint64
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &statusRecorder{ResponseWriter: w}
			inner := new(string)
			r = r.WithContext(context.WithValue(r.Context(), keyRoute, inner))
			next.ServeHTTP(rec, r)
			d := time.Since(start)
			status := rec.statusCode()
			if opts.OnDone != nil {
				opts.OnDone(r, status, d)
			}
			if rec.hijacked {
				status = http.StatusSwitchingProtocols
			}
			if status < 400 && opts.SampleEvery > 1 && n.Add(1)%opts.SampleEvery != 0 {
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
			if status >= 500 {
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
