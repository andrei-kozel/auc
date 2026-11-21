package realtime

import "encoding/json"

// Message types and close codes of the privileged WebSocket protocol (ADR-0005).
// TypeScript copies are generated into the frontend by tygo.

// Client → server message types.
const (
	MsgSubscribe   = "subscribe"
	MsgUnsubscribe = "unsubscribe"
)

// Server → client message types.
const (
	MsgHello      = "hello"
	MsgSubscribed = "subscribed"
	MsgEvent      = "event"
	MsgError      = "error"
)

// Close codes. 1012 is the standard "Service Restart"; 4xxx are application codes.
const (
	CloseServiceRestart = 1012 // deploy or shutdown: reconnect after ReconnectInMs, resume by seq
	CloseResync         = 4008 // client too slow or lost events: reload the snapshot, then resume
	CloseUnauthorized   = 4401 // session ended: log in again
	CloseForbidden      = 4403 // permission revoked: leave the auction
	ClosePolicy         = 1008 // protocol abuse (rate, size, malformed messages)
)

// ClientMessage is any message the client sends.
type ClientMessage struct {
	Type      string `json:"type"`
	AuctionID string `json:"auctionId,omitempty"`
	// AfterSeq resumes a subscription: the server sends events with seq > AfterSeq, or
	// closes with 4008 if they are no longer available (resume arrives with M1-04).
	AfterSeq int64 `json:"afterSeq,omitempty"`
}

// ServerMessage is any message the server sends.
type ServerMessage struct {
	Type string `json:"type"`
	// hello
	ServerTime  int64 `json:"serverTime,omitempty"`  // Unix ms; the client derives its clock offset
	HeartbeatMs int64 `json:"heartbeatMs,omitempty"` // server ping interval
	// subscribed, event, error
	AuctionID string `json:"auctionId,omitempty"`
	Seq       int64  `json:"seq,omitempty"`
	// event: a privileged event DTO (defined with M1-04)
	Event json.RawMessage `json:"event,omitempty"`
	// error
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// CloseReason is the JSON reason sent with CloseServiceRestart.
type CloseReason struct {
	ReconnectInMs int64 `json:"reconnectInMs"`
}
