package httpx

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// M3 QA-13: requests shed on purpose are logged at warn, one in 100; other 5xx stay errors.
func TestAccessLogSamplesShedRequests(t *testing.T) {
	var buf strings.Builder
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	h := AccessLog(logger, AccessLogOptions{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/shed" {
			Shed(r)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	for range 250 {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/shed", nil))
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/down", nil))
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("%d lines, want 3 sampled shed + 1 error:\n%s", len(lines), buf.String())
	}
	for _, l := range lines[:3] {
		if !strings.Contains(l, `"level":"WARN"`) {
			t.Errorf("shed line not at warn: %s", l)
		}
	}
	if !strings.Contains(lines[3], `"level":"ERROR"`) {
		t.Errorf("other 503 not at error: %s", lines[3])
	}
}
