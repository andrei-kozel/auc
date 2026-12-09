package app

import (
	"net/http"
	"strings"
	"testing"

	"auc/backend/internal/httpapi/dto"
)

// TestInviteEndToEnd: a streamer invites, a user without a handle previews and accepts, and
// the token never reaches the logs.
func TestInviteEndToEnd(t *testing.T) {
	alice := startApp(t)
	alice.login("/")
	wantStatus(t, alice.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "alice_streams"}, true), http.StatusCreated)
	resp := alice.do("POST", "/api/v1/moderators/invites", dto.InviteCreate{Preset: "moderator"}, true)
	wantStatus(t, resp, http.StatusCreated)
	created := decode[dto.InviteCreated](t, resp)
	_, token, ok := strings.Cut(created.URL, "#t=")
	if !ok || token == "" {
		t.Fatalf("invite url %q has no token", created.URL)
	}

	bob := alice.asNewBrowser()
	alice.oidc.SetUser("bob-subject", "Bob")
	bob.login("/")
	prev := bob.do("POST", "/api/v1/invites/preview", dto.InviteToken{Token: token}, true)
	wantStatus(t, prev, http.StatusOK)
	if p := decode[dto.InvitePreview](t, prev); p.StreamerHandle != "alice_streams" {
		t.Fatalf("preview = %+v", p)
	}
	wantStatus(t, bob.do("POST", "/api/v1/invites/accept", dto.InviteToken{Token: token}, true), http.StatusOK)

	list := decode[dto.ModeratorList](t, alice.do("GET", "/api/v1/moderators", nil, false))
	if len(list.Items) != 1 || list.Items[0].Name != "Bob" || list.Items[0].Status != dto.ModeratorActive {
		t.Fatalf("moderators = %+v", list.Items)
	}
	wantStatus(t, bob.do("GET", "/api/v1/moderating", nil, false), http.StatusNotImplemented)
	// Positive control: the requests that carried the token were logged, so the check below
	// looks at real request logs rather than an empty buffer.
	logs := alice.logs.String()
	if !strings.Contains(logs, "/api/v1/invites/accept") || !strings.Contains(logs, "/api/v1/invites/preview") {
		t.Fatalf("the invite requests are not in the captured logs:\n%s", logs)
	}
	if strings.Contains(logs, token) {
		t.Fatal("the invite token is in the logs")
	}
}
