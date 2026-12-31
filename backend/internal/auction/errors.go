package auction

import (
	"errors"
	"fmt"
	"slices"
)

// Code classifies a rejected command so the transport can map it (HTTP status, WS error).
type Code string

const (
	CodeInvalid       Code = "invalid"        // the command itself is malformed
	CodeNotFound      Code = "not_found"      // a referenced lot or bid does not exist
	CodeForbidden     Code = "forbidden"      // the actor lacks a permission
	CodeConflict      Code = "conflict"       // the state changed; the command no longer fits
	CodeLimit         Code = "limit"          // a plan or abuse limit is reached
	CodeEnded         Code = "ended"          // the auction is no longer live
	CodeNotInvertible Code = "not_invertible" // undo across a final event
	CodeDependents    Code = "dependents"     // undo needs later events undone together

	CodeUnknownCommand Code = "unknown_command" // DecodeCommand: no such wire type
	CodeQueueNotEmpty  Code = "queue_not_empty" // auction.end, wheel.spin/confirm while bids are pending; Error.Count = how many

	CodeWheelEmpty     Code = "wheel_empty"      // no slot with weight > 0
	CodeSpinInProgress Code = "spin_in_progress" // the previous spin on this wheel has not reached EndsAt
	CodeGameRunning    Code = "game_running"     // wheel.start or wheel.confirm while a game is not over
	CodeSealRequired   Code = "seal_required"    // a verifiable spin without wheel.seal before it
	CodeSpinStale      Code = "spin_stale"       // wheel.confirm names a spin that is not the latest, or the lots changed since
	CodeTimerRunning   Code = "timer_running"    // wheel.spin while the auction timer runs (m2-design §11)

	// M4 (m4-design §4.3, §4.4): rolled_back from M4 PR 10; too_many_dependents in M4 PR 9.
	CodeRolledBack        Code = "rolled_back"         // undo of an event a rollback reverted; Error.Seq = that RolledBack
	CodeTooManyDependents Code = "too_many_dependents" // undo targets + dependents > MaxUndoTargets; Error.Seq = earliest target
)

// Limit names, set in Error.Limit when Code is CodeLimit.
const (
	LimitBids = "bids"
	LimitLots = "lots"
)

// Error is a rejected command. Msg is for logs and developers; clients translate Code.
type Error struct {
	Code  Code
	Msg   string
	Limit string // which limit was hit (LimitBids, LimitLots) when Code is CodeLimit
	Count int    // CodeQueueNotEmpty: number of pending bids
	// Seq is the event the client acts on next (m4-design §4.3, §4.5): CodeRolledBack the
	// RolledBack to undo instead, CodeTooManyDependents the earliest target (roll back to
	// before it), CodeConflict of a rollback the event someone acted with since the preview.
	// 0 when not applicable.
	Seq int64
}

func (e *Error) Error() string { return fmt.Sprintf("auction: %s: %s", e.Code, e.Msg) }

func errorf(code Code, format string, args ...any) error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, args...)}
}

func limitError(limit string, format string, args ...any) error {
	return &Error{Code: CodeLimit, Limit: limit, Msg: fmt.Sprintf(format, args...)}
}

// CodeOf returns the Code of a domain error, or "" for any other error.
func CodeOf(err error) Code {
	var de *Error
	if errors.As(err, &de) {
		return de.Code
	}
	var dep *DependentsError
	if errors.As(err, &dep) {
		return CodeDependents
	}
	return ""
}

// DependentsError lists later events that must be undone together with the targets
// (ADR-0004): the client shows them and asks the user to confirm.
type DependentsError struct {
	Seqs []int64
}

func (e *DependentsError) Error() string {
	s := slices.Clone(e.Seqs)
	slices.Sort(s)
	return fmt.Sprintf("auction: dependents: undo also needs events %v", s)
}
