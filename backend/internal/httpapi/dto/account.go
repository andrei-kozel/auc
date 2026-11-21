package dto

// Me is the logged-in user (GET /api/v1/me).
type Me struct {
	User     User      `json:"user"`
	Streamer *Streamer `json:"streamer" tstype:"Streamer | null,required"` // null until the user picks a handle
	// SuggestedHandle is offered in the handle picker (the Twitch login name when free).
	SuggestedHandle string `json:"suggestedHandle,omitempty"`
}

// User is an account. No email: none is ever stored (ADR-0011).
type User struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	Role        string `json:"role"` // user or admin
}

// Streamer is a user with a public handle.
type Streamer struct {
	Handle string `json:"handle"`
}

// HandleAvailability answers GET /api/v1/handles/{handle}.
type HandleAvailability struct {
	Handle    string `json:"handle"`
	Available bool   `json:"available"`
	// Reason is set when Available is false: handle_invalid, handle_reserved or handle_taken.
	Reason string `json:"reason,omitempty"`
}

// ClaimHandleRequest is the body of POST /api/v1/me/handle.
type ClaimHandleRequest struct {
	Handle string `json:"handle"`
}

// PublicStreamer is the public profile behind /@handle (GET /api/public/s/{handle}).
type PublicStreamer struct {
	Handle      string `json:"handle"`
	DisplayName string `json:"displayName"`
}
