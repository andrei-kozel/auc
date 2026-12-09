package admin

import (
	"net/http"

	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
)

// The handlers of later M5 steps (17: privacy requests)
// answer 501 until they land.

func notImplemented(w http.ResponseWriter) {
	httpx.WriteError(w, http.StatusNotImplemented, dto.CodeNotImplemented, "not implemented yet")
}

func (h *Handlers) Participants(w http.ResponseWriter, _ *http.Request)    { notImplemented(w) }
func (h *Handlers) PrivacyRequests(w http.ResponseWriter, _ *http.Request) { notImplemented(w) }
func (h *Handlers) PrivacyRequest(w http.ResponseWriter, _ *http.Request)  { notImplemented(w) }
func (h *Handlers) ExecutePrivacy(w http.ResponseWriter, _ *http.Request)  { notImplemented(w) }
func (h *Handlers) RejectPrivacy(w http.ResponseWriter, _ *http.Request)   { notImplemented(w) }
func (h *Handlers) ExportPrivacy(w http.ResponseWriter, _ *http.Request)   { notImplemented(w) }
