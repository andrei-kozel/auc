package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"auc/backend/internal/auth"
	"auc/backend/internal/history"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/profanity"
	"auc/backend/internal/publicpage"
)

// Canonical query of each public history route (m5-design §3.1): only these parameters,
// each at most once, in this order, none empty. Anything else is 400 before any database
// work (V2), cached like history so junk cannot bypass the edge cache.
var (
	auctionsQuery     = []string{"type", "from", "to", "nickname", "cursor"}
	participantsQuery = []string{"type"}
	lotsQuery         = []string{"type"}
)

// maxRangeDays bounds from..to (to inclusive).
const maxRangeDays = 366

// auctionType is auctions_type_format.
var auctionType = regexp.MustCompile(`^(games|movies|series|anime|videos|other|custom:[a-z0-9-]{1,40})$`)

// errQuery is a query that is not canonical; its text is the 400 message.
type errQuery string

func (e errQuery) Error() string { return string(e) }

// canonicalQuery parses raw (r.URL.RawQuery) against the allowed names in order. Values are
// compared after percent-decoding.
func canonicalQuery(raw string, allowed []string) (map[string]string, error) {
	out := map[string]string{}
	if raw == "" {
		return out, nil
	}
	next := 0
	for part := range strings.SplitSeq(raw, "&") {
		k, v, ok := strings.Cut(part, "=")
		if !ok || v == "" {
			return nil, errQuery("empty query parameter " + k)
		}
		i := next
		for i < len(allowed) && allowed[i] != k {
			i++
		}
		if i == len(allowed) {
			return nil, errQuery(fmt.Sprintf("unknown, repeated or misplaced query parameter %q (allowed in this order: %s)", k, strings.Join(allowed, ", ")))
		}
		val, err := url.QueryUnescape(v)
		if err != nil || val == "" || !utf8.ValidString(val) {
			return nil, errQuery("bad value of " + k)
		}
		out[k] = val
		next = i + 1
	}
	return out, nil
}

// publicFilter is the parsed query of the auction list.
type publicFilter struct {
	typ, nickname, cursor string
	from, to              time.Time
}

func parseAuctionsQuery(raw string) (publicFilter, error) {
	q, err := canonicalQuery(raw, auctionsQuery)
	if err != nil {
		return publicFilter{}, err
	}
	f := publicFilter{typ: q["type"], nickname: q["nickname"], cursor: q["cursor"]}
	if f.typ != "" && !auctionType.MatchString(f.typ) {
		return publicFilter{}, errQuery("bad type")
	}
	for _, k := range []string{"from", "to"} {
		v, ok := q[k]
		if !ok {
			continue
		}
		d, err := time.Parse(time.DateOnly, v)
		if err != nil {
			return publicFilter{}, errQuery(k + " must be a date YYYY-MM-DD")
		}
		if k == "from" {
			f.from = d
		} else {
			f.to = d.AddDate(0, 0, 1) // inclusive
		}
	}
	if !f.from.IsZero() && !f.to.IsZero() {
		if !f.to.After(f.from) {
			return publicFilter{}, errQuery("to is before from")
		}
		if f.to.Sub(f.from) > (maxRangeDays+1)*24*time.Hour {
			return publicFilter{}, errQuery(fmt.Sprintf("the range is longer than %d days", maxRangeDays))
		}
	}
	if n := utf8.RuneCountInString(f.nickname); f.nickname != "" && n > 64 {
		return publicFilter{}, errQuery("nickname is longer than 64 characters")
	}
	if f.cursor != "" {
		if len(f.cursor) > 128 {
			return publicFilter{}, errQuery("bad cursor")
		}
		if _, _, err := history.DecodeCursor(f.cursor); err != nil {
			return publicFilter{}, errQuery("bad cursor")
		}
	}
	return f, nil
}

// typeQuery parses the ?type= of participants (optional) and lots (required).
func typeQuery(raw string, allowed []string, required bool) (string, error) {
	q, err := canonicalQuery(raw, allowed)
	if err != nil {
		return "", err
	}
	t, ok := q["type"]
	switch {
	case !ok && required:
		return "", errQuery("type is required")
	case ok && !auctionType.MatchString(t):
		return "", errQuery("bad type")
	}
	return t, nil
}

// PublicHistoryQueries is what the public history handlers read (history.PublicQueries).
type PublicHistoryQueries interface {
	Auctions(ctx context.Context, streamerID string, f history.AuctionFilter) ([]history.AuctionRow, string, error)
	ParticipantsByNickname(ctx context.Context, streamerID, nickname string) ([]string, error)
	Auction(ctx context.Context, streamerID, auctionID string, withContributors bool) (history.AuctionRow, []history.LotRowPublic, error)
	Participants(ctx context.Context, streamerID, typ string) ([]history.ParticipantRank, error)
	PopularLots(ctx context.Context, streamerID, lotType string) ([]history.PopularLot, error)
	Ticket(ctx context.Context, id string, now time.Time) (history.TicketRow, error)
}

// publicHistory implements PublicHandlers (m5-design §3.1–§3.4; M5 PR 7).
type publicHistory struct {
	resolve *PublicResolve
	q       PublicHistoryQueries
	filter  *profanity.Filter
}

var _ PublicHandlers = (*publicHistory)(nil)

// NewPublicHistory returns the public history handlers. filter is the profanity filter
// applied while the streamer keeps it on (nil: profanity.Default()).
func NewPublicHistory(resolve *PublicResolve, q PublicHistoryQueries, filter *profanity.Filter) PublicHandlers {
	if filter == nil {
		filter = profanity.Default()
	}
	return &publicHistory{resolve: resolve, q: q, filter: filter}
}

// clean is the text filter of the page's public responses.
func (h *publicHistory) clean(p publicpage.Page) func(string) string {
	if !p.Settings.ProfanityFilter {
		return nil
	}
	return h.filter.Clean
}

// badQuery answers a non-canonical query: 400, cached like history (§3.1).
func badQuery(w http.ResponseWriter, r *http.Request, err error) {
	httpx.PublicCache(w, httpx.CacheHistory, canonicalHandle(r))
	httpx.WriteError(w, http.StatusBadRequest, dto.CodeBadRequest, err.Error())
}

// canonicalHandle is r's {handle} when it is a valid canonical handle, else "".
func canonicalHandle(r *http.Request) string {
	raw := r.PathValue("handle")
	if auth.NormalizeHandle(raw) != raw || auth.CheckHandle(raw) != auth.HandleOK {
		return ""
	}
	return raw
}

func (h *publicHistory) fail(w http.ResponseWriter, r *http.Request, op string, err error) {
	h.resolve.unavailable(w, r, op, err)
}

// Auctions handles GET /api/public/s/{handle}/auctions.
func (h *publicHistory) Auctions(w http.ResponseWriter, r *http.Request) {
	f, err := parseAuctionsQuery(r.URL.RawQuery)
	if err != nil {
		badQuery(w, r, err)
		return
	}
	page, ok := h.resolve.Page(w, r, httpx.CacheHistory, false)
	if !ok {
		return
	}
	filter := history.AuctionFilter{Type: f.typ, From: f.from, To: f.to, Cursor: f.cursor}
	if f.nickname != "" {
		if !page.Settings.ShowNicknames {
			httpx.PublicCache(w, httpx.CacheHistory, page.Handle)
			httpx.WriteError(w, http.StatusNotFound, dto.CodeNicknamesHidden, "this page does not show nicknames")
			return
		}
		ids, err := h.q.ParticipantsByNickname(r.Context(), page.StreamerID, f.nickname)
		if err != nil {
			h.fail(w, r, "nickname lookup", err)
			return
		}
		filter.ParticipantIDs = ids
	}
	rows, next, err := h.q.Auctions(r.Context(), page.StreamerID, filter)
	if err != nil {
		h.fail(w, r, "auctions", err)
		return
	}
	httpx.PublicCache(w, httpx.CacheHistory, page.Handle)
	httpx.WriteJSON(w, http.StatusOK, dto.NewPublicAuctionList(rows, next, page.Settings, h.clean(page)))
}

// Auction handles GET /api/public/s/{handle}/auctions/{id}.
func (h *publicHistory) Auction(w http.ResponseWriter, r *http.Request) {
	if _, err := canonicalQuery(r.URL.RawQuery, nil); err != nil {
		badQuery(w, r, err)
		return
	}
	page, ok := h.resolve.Page(w, r, httpx.CacheHistory, false)
	if !ok {
		return
	}
	a, lots, err := h.q.Auction(r.Context(), page.StreamerID, r.PathValue("id"), page.Settings.ShowNicknames)
	if errors.Is(err, history.ErrAuctionNotFound) {
		httpx.PublicCache(w, httpx.CacheHistory, page.Handle)
		httpx.WriteError(w, http.StatusNotFound, dto.CodeAuctionNotFound, "no such auction")
		return
	}
	if err != nil {
		h.fail(w, r, "auction", err)
		return
	}
	httpx.PublicCache(w, httpx.CacheHistory, page.Handle)
	httpx.WriteJSON(w, http.StatusOK, dto.NewPublicAuctionDetail(a, lots, page.Settings, h.clean(page)))
}

// Participants handles GET /api/public/s/{handle}/participants.
func (h *publicHistory) Participants(w http.ResponseWriter, r *http.Request) {
	typ, err := typeQuery(r.URL.RawQuery, participantsQuery, false)
	if err != nil {
		badQuery(w, r, err)
		return
	}
	page, ok := h.resolve.Page(w, r, httpx.CacheHistory, false)
	if !ok {
		return
	}
	var rows []history.ParticipantRank
	if page.Settings.ShowNicknames {
		if rows, err = h.q.Participants(r.Context(), page.StreamerID, typ); err != nil {
			h.fail(w, r, "participants", err)
			return
		}
	}
	httpx.PublicCache(w, httpx.CacheHistory, page.Handle)
	httpx.WriteJSON(w, http.StatusOK, dto.NewPublicParticipantList(rows, page.Settings, h.clean(page)))
}

// Lots handles GET /api/public/s/{handle}/lots?type=.
func (h *publicHistory) Lots(w http.ResponseWriter, r *http.Request) {
	typ, err := typeQuery(r.URL.RawQuery, lotsQuery, true)
	if err != nil {
		badQuery(w, r, err)
		return
	}
	page, ok := h.resolve.Page(w, r, httpx.CacheHistory, false)
	if !ok {
		return
	}
	rows, err := h.q.PopularLots(r.Context(), page.StreamerID, typ)
	if err != nil {
		h.fail(w, r, "popular lots", err)
		return
	}
	httpx.PublicCache(w, httpx.CacheHistory, page.Handle)
	httpx.WriteJSON(w, http.StatusOK, dto.NewPublicPopularLots(typ, rows, h.clean(page)))
}
