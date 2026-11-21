package engine

import (
	"errors"
	"fmt"
)

// Errors the engine returns besides domain errors (*auction.Error, *auction.DependentsError),
// which pass through unchanged. httpapi maps both to status codes (m1-design §4.9).
var (
	ErrNotFound       = errors.New("engine: auction not found")
	ErrForbidden      = errors.New("engine: not allowed")
	ErrBadRequest     = errors.New("engine: bad request")
	ErrHandleRequired = errors.New("engine: pick a handle first")
	ErrBusy           = errors.New("engine: auction busy")
	ErrUnavailable    = errors.New("engine: auction unavailable")
	ErrRateLimited    = errors.New("engine: too many table-wide commands; wait a moment")

	// errNotOwner: another instance holds the lease (ADR-0003).
	errNotOwner = errors.New("engine: lease held by another instance")
	// errFenced: the lease changed hands; this actor must stop without writing.
	errFenced = errors.New("engine: fenced")
	// errEnded: the auction has ended; reads use the final snapshot.
	errEnded = errors.New("engine: auction ended")
)

// ConflictError is a command sent with a stale expectSeq, or a domain conflict (Err) with
// the seq it was decided at.
type ConflictError struct {
	Seq int64
	Err error
}

func (e *ConflictError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("engine: conflict: current seq is %d", e.Seq)
}

func (e *ConflictError) Unwrap() error { return e.Err }

// LiveAuctionExistsError: the streamer already has a live auction (one per streamer, M1-12).
type LiveAuctionExistsError struct{ AuctionID string }

func (e *LiveAuctionExistsError) Error() string {
	return "engine: live auction exists: " + e.AuctionID
}

func badRequest(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrBadRequest, fmt.Sprintf(format, args...))
}
