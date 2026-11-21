package app

import (
	"net/http"
	"strings"
	"testing"

	"auc/backend/internal/httpapi/dto"
)

// doRaw sends body as is (application/json, allowed Origin).
func (e *e2e) doRaw(method, path, body string) *http.Response {
	e.t.Helper()
	req, _ := http.NewRequest(method, "http://"+publicHost+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://"+publicHost)
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	e.t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// M1 review M11: every write endpoint answers an over-limit body with 413, a malformed one
// with 400 (M0 M14).
func TestWriteEndpointsAnswerOversizedBodiesWith413(t *testing.T) {
	e := startApp(t)
	e.login("/")
	wantStatus(t, e.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "big_bodies"}, true), http.StatusCreated)
	resp := e.do("POST", "/api/v1/auctions", dto.CreateAuctionRequest{Name: "Bodies", Type: "games"}, true)
	wantStatus(t, resp, http.StatusCreated)
	id := decode[dto.AuctionSummary](t, resp).ID

	huge := `{"name":"` + strings.Repeat("a", 2<<20) + `"}` // above the 1 MiB limit of the big routes
	for _, c := range []struct{ method, path string }{
		{"POST", "/api/v1/auctions"},
		{"POST", "/api/v1/auctions/" + id + "/commands"},
		{"POST", "/api/v1/saves"},
		{"PUT", "/api/v1/saves/" + id},
		{"PUT", "/api/v1/settings"},
		{"PUT", "/api/v1/wheel"},
		{"POST", "/api/v1/wheel/spin"},
	} {
		resp := e.doRaw(c.method, c.path, huge)
		wantStatus(t, resp, http.StatusRequestEntityTooLarge)
		if body := decode[dto.ErrorBody](t, resp); body.Code != dto.CodeBadRequest {
			t.Errorf("%s %s: code %q", c.method, c.path, body.Code)
		}
		wantStatus(t, e.doRaw(c.method, c.path, `{"name":`), http.StatusBadRequest)
	}
}
