package engine

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db"
)

// ErrorCode maps an engine or domain error to its stable code (m1-design §4.9); nil is "ok".
func ErrorCode(err error) string {
	var (
		conflict *ConflictError
		live     *LiveAuctionExistsError
	)
	switch {
	case err == nil:
		return "ok"
	case errors.As(err, &conflict):
		return dto.CodeConflict
	case errors.As(err, &live):
		return dto.CodeLiveAuctionExists
	case errors.Is(err, ErrBadRequest):
		return dto.CodeBadRequest
	case errors.Is(err, ErrNotFound):
		return dto.CodeAuctionNotFound
	case errors.Is(err, ErrForbidden):
		return dto.CodeForbidden
	case errors.Is(err, ErrHandleRequired):
		return dto.CodeHandleRequired
	case errors.Is(err, ErrBlocked):
		return dto.CodeBlocked
	case errors.Is(err, ErrBusy):
		return dto.CodeBusy
	case errors.Is(err, ErrRateLimited):
		return dto.CodeRateLimited
	case errors.Is(err, ErrUnavailable), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded),
		db.IsTransient(err):
		// A database blip anywhere (not only in the commit) is 503 + Retry-After, so the
		// client retries with the same clientCmdId (m1-design §4.9, M1 review M12).
		return dto.CodeUnavailable
	}
	switch auction.CodeOf(err) {
	case auction.CodeInvalid:
		return dto.CodeInvalid
	case auction.CodeUnknownCommand:
		return dto.CodeUnknownCommand
	case auction.CodeForbidden:
		return dto.CodeForbidden
	case auction.CodeNotFound:
		return dto.CodeNotFound
	case auction.CodeConflict:
		return dto.CodeConflict
	case auction.CodeLimit:
		return dto.CodeLimit
	case auction.CodeEnded:
		return dto.CodeEnded
	case auction.CodeNotInvertible:
		return dto.CodeNotInvertible
	case auction.CodeDependents:
		return dto.CodeDependents
	case auction.CodeQueueNotEmpty:
		return dto.CodeQueueNotEmpty
	case auction.CodeWheelEmpty:
		return dto.CodeWheelEmpty
	case auction.CodeSpinInProgress:
		return dto.CodeSpinInProgress
	case auction.CodeGameRunning:
		return dto.CodeGameRunning
	case auction.CodeSealRequired:
		return dto.CodeSealRequired
	case auction.CodeSpinStale:
		return dto.CodeSpinStale
	case auction.CodeTimerRunning:
		return dto.CodeTimerRunning
	case auction.CodePaidChoiceRequired:
		return dto.CodePaidChoiceRequired
	case auction.CodeRolledBack:
		return dto.CodeRolledBack
	case auction.CodeTooManyDependents:
		return dto.CodeTooManyDependents
	}
	return dto.CodeInternal
}

// ErrorResponse returns the HTTP status and body for err (m1-design §4.9). The message of a
// domain error is safe to show (it names ids, never personal data); internal errors get a
// generic message and must be logged by the caller.
func ErrorResponse(err error) (int, dto.ErrorBody) {
	code := ErrorCode(err)
	body := dto.ErrorBody{Code: code, Message: genericMessage[code]}
	var (
		conflict *ConflictError
		live     *LiveAuctionExistsError
		dep      *auction.DependentsError
		de       *auction.Error
	)
	switch {
	case errors.As(err, &de):
		// Domain messages name ids and rules only, never personal data or internals.
		body.Message = de.Msg
		body.Limit = de.Limit
		if de.Code == auction.CodeQueueNotEmpty || de.Code == auction.CodePaidChoiceRequired {
			n := de.Count
			body.Count = &n
		}
		// The event the client acts on next (m4-design §4.3, §7.1).
		if de.Code == auction.CodeRolledBack || de.Code == auction.CodeTooManyDependents {
			seq := de.Seq
			body.Seq = &seq
		}
	case errors.Is(err, ErrBadRequest):
		body.Message = strings.TrimPrefix(err.Error(), ErrBadRequest.Error()+": ")
	}
	if body.Message == "" {
		body.Message = "request failed"
	}
	status := http.StatusInternalServerError
	switch code {
	case dto.CodeInvalid, dto.CodeUnknownCommand, dto.CodeBadRequest:
		status = http.StatusBadRequest
	case dto.CodeAuctionNotFound:
		status = http.StatusNotFound
	case dto.CodeForbidden, dto.CodeHandleRequired, dto.CodeBlocked:
		status = http.StatusForbidden
	case dto.CodeNotFound, dto.CodeLimit, dto.CodeEnded, dto.CodeNotInvertible, dto.CodeLiveAuctionExists, dto.CodeQueueNotEmpty,
		dto.CodeWheelEmpty, dto.CodeSpinInProgress, dto.CodeSpinStale, dto.CodeGameRunning, dto.CodeSealRequired, dto.CodeTimerRunning, dto.CodePaidChoiceRequired,
		dto.CodeRolledBack, dto.CodeTooManyDependents:
		status = http.StatusConflict
	case dto.CodeConflict:
		status = http.StatusConflict
		if errors.As(err, &conflict) {
			seq := conflict.Seq
			body.Seq = &seq
		}
	case dto.CodeDependents:
		status = http.StatusConflict
		if errors.As(err, &dep) {
			body.Seqs = dep.Seqs
		}
	case dto.CodeRateLimited:
		status = http.StatusTooManyRequests
	case dto.CodeBusy, dto.CodeUnavailable:
		status = http.StatusServiceUnavailable
		body.Message = "try again"
	default:
		body.Message = "internal error"
	}
	if errors.As(err, &live) {
		body.AuctionID = live.AuctionID
		body.Message = "you already have a live auction"
	}
	return status, body
}

// genericMessage is the message of every non-domain error: engine internals (error
// strings such as "engine: not allowed") never reach clients (QA BUG-15). Clients
// translate the code anyway.
var genericMessage = map[string]string{
	dto.CodeBadRequest:        "bad request",
	dto.CodeAuctionNotFound:   "no such auction",
	dto.CodeForbidden:         "not allowed",
	dto.CodeHandleRequired:    "pick a handle first",
	dto.CodeBlocked:           "this streamer is blocked",
	dto.CodeConflict:          "the auction changed; reload it",
	dto.CodeLiveAuctionExists: "you already have a live auction",
	dto.CodeBusy:              "try again",
	dto.CodeUnavailable:       "try again",
	dto.CodeRateLimited:       "too many requests of this kind; wait a moment",
	dto.CodeInternal:          "internal error",
}
