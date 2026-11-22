// Package httpx holds the HTTP middleware chain and JSON helpers shared by every route
// group: request id → real IP → access log → recover → rate limit → body limit → handler
// (docs/architecture/README.md, item 5). Recover sits inside the request id and the access
// log so a panic is logged with its request id and counted as a 5xx.
package httpx

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"runtime/debug"
	"strings"
	"time"

	"golang.org/x/time/rate"
)

// Middleware wraps a handler.
type Middleware func(http.Handler) http.Handler

// Chain applies middleware so that the first one listed runs first.
func Chain(h http.Handler, mw ...Middleware) http.Handler {
	for i := len(mw) - 1; i >= 0; i-- {
		h = mw[i](h)
	}
	return h
}

type ctxKey int

const (
	keyRequestID ctxKey = iota
	keyClientIP
	keyRoute // *string filled by InnerRoute
	keyShed  // *atomic.Bool set by Shed
)

// RequestID returns the id assigned by WithRequestID, or "".
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(keyRequestID).(string)
	return id
}

// ClientIP returns the client address chosen by RealIP (the zero Addr if unknown).
func ClientIP(ctx context.Context) netip.Addr {
	ip, _ := ctx.Value(keyClientIP).(netip.Addr)
	return ip
}

// WithRequestID gives every request a random id, returned in X-Request-Id. An incoming
// X-Request-Id is ignored: clients must not choose ids that end up in our logs.
func WithRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 8)
		_, _ = rand.Read(b)
		id := hex.EncodeToString(b)
		w.Header().Set("X-Request-Id", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), keyRequestID, id)))
	})
}

// RealIP determines the client address. The header (CF-Connecting-IP) is trusted only when
// the TCP peer is one of the trusted proxies; otherwise anyone could spoof it.
//
// The header must hold exactly one address. A list ("client, proxy", as X-Forwarded-For
// carries) means CLIENT_IP_HEADER names the wrong header: its leftmost entry is whatever the
// client sent, so the value is ignored, the peer address is used and a warning is logged at
// most once a minute. logger may be nil.
func RealIP(logger *slog.Logger, trusted []netip.Prefix, header string) Middleware {
	warn := &rate.Sometimes{First: 1, Interval: time.Minute}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := peerIP(r.RemoteAddr)
			if header != "" && ip.IsValid() && isTrusted(ip, trusted) {
				// Every line of the header counts: a second line (or a list) means the value is
				// not one address a proxy wrote (M1 review L4).
				vals := r.Header.Values(header)
				v := strings.TrimSpace(strings.Join(vals, ","))
				switch {
				case v == "":
				case len(vals) > 1 || strings.Contains(v, ","):
					if logger != nil {
						warn.Do(func() {
							logger.WarnContext(r.Context(), "client IP header holds a list; using the peer address. CLIENT_IP_HEADER must name a single-address header such as CF-Connecting-IP",
								"header", header)
						})
					}
				default:
					if fwd, err := netip.ParseAddr(v); err == nil {
						ip = fwd.Unmap()
					}
				}
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), keyClientIP, ip)))
		})
	}
}

func peerIP(remoteAddr string) netip.Addr {
	if ap, err := netip.ParseAddrPort(remoteAddr); err == nil {
		return ap.Addr().Unmap()
	}
	if a, err := netip.ParseAddr(remoteAddr); err == nil {
		return a.Unmap()
	}
	return netip.Addr{}
}

func isTrusted(ip netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// TruncateIP returns the network an address belongs to, for logs: IPv4 /24, IPv6 /48.
// Full addresses are never written to disk (ADR-0013).
func TruncateIP(ip netip.Addr) string {
	if !ip.IsValid() {
		return ""
	}
	ip = ip.Unmap()
	bits := 24
	if ip.Is6() {
		bits = 48
	}
	p, err := ip.Prefix(bits)
	if err != nil {
		return ""
	}
	return p.String()
}

// Recover turns a panic into a 500 response and an error log line. http.ErrAbortHandler is
// re-raised, as net/http expects.
func Recover(logger *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				v := recover()
				if v == nil {
					return
				}
				if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
					panic(v)
				}
				route := r.Pattern
				if holder, ok := r.Context().Value(keyRoute).(*string); ok && *holder != "" {
					route = *holder // the inner route InnerRoute matched (M1 review L5)
				}
				logger.ErrorContext(r.Context(), "panic in handler", "panic", v, "request_id", RequestID(r.Context()),
					"route", route, "stack", string(debug.Stack()))
				WriteError(w, http.StatusInternalServerError, "internal", "internal error")
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// MaxBytes limits request bodies.
func MaxBytes(n int64) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, n)
			}
			next.ServeHTTP(w, r)
		})
	}
}

// SecurityHeaders sets headers every API response carries.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

// NoStore marks responses as private and uncacheable (session-authenticated routes).
func NoStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// SameOrigin is the CSRF defence for cookie-authenticated routes (ADR-0011): state-changing
// requests must carry an Origin from the allow-list and a JSON body. SameSite=Lax cookies
// alone do not cover same-site subdomains or older browsers.
func SameOrigin(allowed []string) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions:
				next.ServeHTTP(w, r)
				return
			}
			if !OriginAllowed(r.Header.Get("Origin"), allowed) {
				WriteError(w, http.StatusForbidden, "forbidden", "origin not allowed")
				return
			}
			if r.ContentLength != 0 || r.Header.Get("Content-Type") != "" {
				ct := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]))
				if ct != "application/json" {
					WriteError(w, http.StatusUnsupportedMediaType, "bad_request", "body must be application/json")
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// OriginAllowed reports whether origin exactly matches one of allowed.
func OriginAllowed(origin string, allowed []string) bool {
	if origin == "" || origin == "null" {
		return false
	}
	for _, a := range allowed {
		if origin == a {
			return true
		}
	}
	return false
}

// WriteJSON writes v as JSON with the given status.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// errorBody mirrors dto.Error without importing it (httpx sits below httpapi).
type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// WriteError writes the standard error body.
func WriteError(w http.ResponseWriter, status int, code, message string) {
	WriteJSON(w, status, errorBody{Code: code, Message: message})
}

// DecodeJSON reads a JSON body into v, rejecting unknown fields and trailing data. Map its
// error to a response with WriteDecodeError.
func DecodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	// dec.More is false before a stray "}" or "]", so decode once more and require EOF.
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return err
		}
		return errors.New("unexpected data after JSON body")
	}
	return nil
}

// DecodeErrorStatus is the HTTP status for an error from DecodeJSON: 413 when the body was
// over the MaxBytes limit, 400 otherwise.
func DecodeErrorStatus(err error) int {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusBadRequest
}

// WriteDecodeError answers a request whose body DecodeJSON rejected.
func WriteDecodeError(w http.ResponseWriter, err error) {
	if status := DecodeErrorStatus(err); status == http.StatusRequestEntityTooLarge {
		WriteError(w, status, "bad_request", "request body too large")
		return
	}
	WriteError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
}
