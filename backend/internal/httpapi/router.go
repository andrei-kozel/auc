// Package httpapi wires HTTP routes for the API.
package httpapi

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"auc/backend/internal/ws"
)

// NewRouter returns the root HTTP handler.
func NewRouter(logger *slog.Logger, hub *ws.Hub) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		// TODO: check database and redis once they are wired in.
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})
	_ = hub
	return logRequests(logger, mux)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func logRequests(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		logger.Debug("request", "method", r.Method, "path", r.URL.Path)
		next.ServeHTTP(w, r)
	})
}
