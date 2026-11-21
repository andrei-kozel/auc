// Package dto defines every JSON shape the API sends or accepts. Domain types are never
// serialised to clients directly: a field that leaks here is a privacy bug (ADR-0011,
// ADR-0013). TypeScript types for the frontend are generated from this package with tygo
// (`make gen`), so the two cannot drift.
//
// Three audiences, chosen in one place:
//   - Public: anonymous viewers of /@handle pages. Never per-person amounts, messages or
//     source ids; nicknames only if the streamer opted in.
//   - Privileged: the streamer and moderators. Amounts only with the View amounts permission.
//   - Account: the logged-in user's own data.
package dto

// ErrorBody is the body of every non-2xx JSON response.
type ErrorBody struct {
	// Code is stable and machine-readable; the client translates it.
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Error codes shared by REST and WebSocket.
const (
	CodeBadRequest     = "bad_request"
	CodeUnauthorized   = "unauthorized"
	CodeForbidden      = "forbidden"
	CodeNotFound       = "not_found"
	CodeConflict       = "conflict"
	CodeRateLimited    = "rate_limited"
	CodeUnavailable    = "unavailable"
	CodeInternal       = "internal"
	CodeHandleTaken    = "handle_taken"
	CodeHandleInvalid  = "handle_invalid"
	CodeHandleReserved = "handle_reserved"
	CodeHasHandle      = "has_handle"
)

// Health is returned by /healthz and /readyz.
type Health struct {
	Status   string `json:"status"` // ok, ready, draining, unavailable
	Version  string `json:"version"`
	Instance string `json:"instance,omitempty"`
}
