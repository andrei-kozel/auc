package httpx

import "net/http"

// CacheClass is how long a public response may be kept by browsers and by Cloudflare
// (docs/architecture/m5-design.md §4.2).
type CacheClass int

const (
	// CacheHistory: the profile, history lists, details, participants and popular lots, and
	// their 400/404 answers. One hour at the edge: every change that affects them purges
	// the page's tag (V3), so no stale-while-revalidate (a revalidation is a backend hit).
	CacheHistory CacheClass = iota
	// CacheLive: the live board while an auction runs (rebuilt at most twice a second).
	CacheLive
	// CacheLiveNone: the live board without a visible running auction, and its 404 private.
	CacheLiveNone
	// CacheMissing: a well-formed handle nobody holds (As built M5 PR 6). No write purges
	// a handle that does not exist yet, so a claim must not wait an hour of edge TTL.
	CacheMissing
)

// Cache-Tag values (Cloudflare purges by them; it strips the header before the browser).
const (
	// TagLive marks every live-board response, so all of them can be purged at once.
	TagLive = "live"
	// TagHTML marks the SPA HTML and the public client config; a deploy purges it.
	TagHTML = "html"
)

// StreamerTag is the purge tag of everything public about one streamer ("s:{handle}");
// internal/cdn queues exactly this string.
func StreamerTag(handle string) string { return "s:" + handle }

// PublicCache sets the browser cache, the Cloudflare edge cache and the purge tags of a
// public response of the given class. handle is the canonical handle the response belongs
// to; "" (a handle that cannot exist) sets no tag. Public handlers call it on every answer,
// errors included, except database failures, which use NoStore so an outage is never cached.
func PublicCache(w http.ResponseWriter, class CacheClass, handle string) {
	h := w.Header()
	var tags string
	if handle != "" {
		tags = StreamerTag(handle)
	}
	switch class {
	case CacheLive:
		h.Set("Cache-Control", "public, max-age=1")
		h.Set("Cloudflare-CDN-Cache-Control", "max-age=1, stale-if-error=60")
		tags = joinTags(tags, TagLive)
	case CacheLiveNone:
		h.Set("Cache-Control", "public, max-age=5")
		h.Set("Cloudflare-CDN-Cache-Control", "max-age=5")
		tags = joinTags(tags, TagLive)
	case CacheMissing:
		h.Set("Cache-Control", "public, max-age=30")
		h.Set("Cloudflare-CDN-Cache-Control", "max-age=60")
	default:
		h.Set("Cache-Control", "public, max-age=30")
		h.Set("Cloudflare-CDN-Cache-Control", "max-age=3600, stale-if-error=86400")
	}
	if tags != "" {
		h.Set("Cache-Tag", tags)
	} else {
		h.Del("Cache-Tag")
	}
}

// NoStoreHeaders marks one response as uncacheable (a public handler's 503).
func NoStoreHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Del("Cloudflare-CDN-Cache-Control")
	h.Del("Cache-Tag")
}

func joinTags(a, b string) string {
	if a == "" {
		return b
	}
	return a + "," + b
}
