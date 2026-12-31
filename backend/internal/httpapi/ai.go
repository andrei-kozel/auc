package httpapi

import "net/http"

// AIHandlers serve the streamer's AI settings and rules (docs/architecture/m6-design.md §7)
// behind auth.RequireUser. The settings are the streamer's; a moderator with Review AI may
// read and edit the rules (?streamer=<user id>).
type AIHandlers interface {
	Status(w http.ResponseWriter, r *http.Request)      // GET /api/v1/ai/status
	GetSettings(w http.ResponseWriter, r *http.Request) // GET /api/v1/ai/settings
	PutSettings(w http.ResponseWriter, r *http.Request) // PUT /api/v1/ai/settings
	GetRules(w http.ResponseWriter, r *http.Request)    // GET /api/v1/ai/rules/{kind}?streamer=
	PutRules(w http.ResponseWriter, r *http.Request)    // PUT /api/v1/ai/rules/{kind}?streamer=
}
