package dto

import (
	"time"

	"auc/backend/internal/auction"
)

// The wheel (docs/architecture/m2-design.md §5–§7). The server draws every spin; clients
// animate exactly what it sent (rule W3), so a spin carries the full layout and timing.

// Spin is one drawn spin of the auction wheel or the own wheel list. Animate it with the
// formula of m2-design §2.4: from the rest position PrevStopPos/PrevTotal to StopPos/Total,
// starting at StartAtMs (server clock) for DurationMs. Slots[WinnerIndex] wins.
type Spin struct {
	ID          string         `json:"id"`
	Seq         int64          `json:"seq,omitempty"` // auction wheel: seq of its WheelSpun (wheel.confirm{spinSeq})
	Slots       []WheelSlot    `json:"slots"`
	Segments    []WheelSegment `json:"segments"` // drawing order; tiles [0, total)
	Total       int64          `json:"total"`
	StopPos     int64          `json:"stopPos"`
	WinnerIndex int            `json:"winnerIndex"`
	AtOrBelow   int64          `json:"atOrBelow"` // Σ weights of slots with weight ≤ the winner's
	PrevStopPos int64          `json:"prevStopPos"`
	PrevTotal   int64          `json:"prevTotal"` // 0 = no previous spin (rest angle 0)
	StartAtMs   int64          `json:"startAtMs"` // server clock, Unix ms
	DurationMs  int64          `json:"durationMs"`
	Dividing    int            `json:"dividing"`
	// Current: auction wheel — the spin may be confirmed (no lot weight changed since; the
	// `spin.current` op flips it); own list — the list has not changed since the spin.
	Current bool `json:"current"`
}

// WheelSlot is one slot of a spin. Auction wheel: Key is the lot id and there is no Name —
// show the lot's current name from the auction state (a lot deleted since: "—"); spins of
// up to 2,000 lots stay small and never change when a lot is renamed. Own list: Key is ""
// and Name is the item's name.
type WheelSlot struct {
	Key    string `json:"key"`
	Name   string `json:"name,omitempty"`
	Weight int64  `json:"weight"`
}

// WheelSegment is one drawn piece of slot Slot (m2-design §2.3): wheel positions
// [From, From+Len), drawn clockwise from From/Total·360°.
type WheelSegment struct {
	Slot  int   `json:"slot"`
	Piece int   `json:"piece"`
	From  int64 `json:"from"`
	Len   int64 `json:"len"`
}

// OwnWheel answers GET/PUT /api/v1/wheel: the streamer's own wheel list (one per streamer).
// Version 0 with no items means there is none (never saved, or expired). The list is deleted
// 30 days after its last change or spin (ExpiresAt).
type OwnWheel struct {
	Version   int                 `json:"version"`
	Items     []auction.WheelItem `json:"items"`
	Spin      *Spin               `json:"spin" tstype:"Spin | null,required"` // the latest own spin
	ExpiresAt *time.Time          `json:"expiresAt,omitempty"`
}

// OwnWheelWrite is the body of PUT /api/v1/wheel: the whole list and the version it was read
// at (0 to create). A stale version is 409 conflict with the current version in
// ErrorBody.Seq. Items: ≤ 2,000, names 1..200 characters (lot-name rules), amount 1..10⁹.
type OwnWheelWrite struct {
	Version int                 `json:"version"`
	Items   []auction.WheelItem `json:"items"`
}

// OwnSpinRequest is the body of POST /api/v1/wheel/spin. ClientSpinID
// ([A-Za-z0-9_-]{1,64}) makes retries safe: the same id returns the same spin.
type OwnSpinRequest struct {
	Version      int    `json:"version"`
	ClientSpinID string `json:"clientSpinId"`
}
