package httpapi

import (
	"errors"
	"net/http"
	"time"

	"auc/backend/internal/history"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/publicpage"
)

// Ticket handles GET /api/public/tickets/{id}: a ticket of verifiable random (m7-wheels-design
// §4). Anyone with the link may read it, also when the streamer's page is private; lot names
// appear only when that page shows the auction.
func (h *publicHistory) Ticket(w http.ResponseWriter, r *http.Request) {
	missing := func() {
		httpx.PublicCache(w, httpx.CacheMissing, "")
		httpx.WriteError(w, http.StatusNotFound, dto.CodeNotFound, "no such ticket")
	}
	if _, err := canonicalQuery(r.URL.RawQuery, nil); err != nil {
		badQuery(w, r, err)
		return
	}
	t, err := h.q.Ticket(r.Context(), r.PathValue("id"), time.Now())
	if errors.Is(err, history.ErrTicketNotFound) {
		missing()
		return
	}
	if err != nil {
		h.fail(w, r, "ticket", err)
		return
	}
	page, err := h.resolve.Pages.Resolve(r.Context(), t.Handle)
	if errors.Is(err, publicpage.ErrNotFound) || err == nil && page.Blocked {
		missing()
		return
	}
	if err != nil {
		h.fail(w, r, "ticket", err)
		return
	}
	var names map[string]string
	if t.Open && t.AuctionEnded && !page.Settings.Private {
		_, lots, err := h.q.Auction(r.Context(), page.StreamerID, t.AuctionID, false)
		switch {
		case err == nil:
			names = make(map[string]string, len(lots))
			clean := h.clean(page)
			for _, l := range lots {
				switch {
				case l.NameHidden:
				case clean != nil:
					names[l.ID] = clean(l.Name)
				default:
					names[l.ID] = l.Name
				}
			}
		case !errors.Is(err, history.ErrAuctionNotFound): // hidden by the streamer, or not in history yet
			h.fail(w, r, "ticket", err)
			return
		}
	}
	class := httpx.CacheLiveNone
	if t.Open {
		class = httpx.CacheMissing // names may appear later, when the auction ends
	}
	httpx.PublicCache(w, class, page.Handle)
	httpx.WriteJSON(w, http.StatusOK, dto.NewWheelTicket(t, names))
}
