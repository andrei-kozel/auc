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
)

// Error is a rejected command. Msg is for logs and developers; clients translate Code.
type Error struct {
	Code Code
	Msg  string
}

func (e *Error) Error() string { return fmt.Sprintf("auction: %s: %s", e.Code, e.Msg) }

func errorf(code Code, format string, args ...any) error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, args...)}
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
