package httpx

import (
	"net/http/httptest"
	"testing"
)

// TestPublicCacheHeaders: the header table of m5-design §4.2.
func TestPublicCacheHeaders(t *testing.T) {
	cases := []struct {
		class                 CacheClass
		handle                string
		browser, edge, tagHdr string
	}{
		{CacheHistory, "cool_streamer", "public, max-age=30", "max-age=3600, stale-if-error=86400", "s:cool_streamer"},
		{CacheHistory, "", "public, max-age=30", "max-age=3600, stale-if-error=86400", ""},
		{CacheLive, "cool_streamer", "public, max-age=1", "max-age=1, stale-if-error=60", "s:cool_streamer,live"},
		{CacheLiveNone, "cool_streamer", "public, max-age=5", "max-age=5", "s:cool_streamer,live"},
		{CacheLiveNone, "", "public, max-age=5", "max-age=5", "live"},
		{CacheMissing, "", "public, max-age=30", "max-age=60", ""},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		rec.Header().Set("Cache-Tag", "stale")
		PublicCache(rec, c.class, c.handle)
		h := rec.Header()
		if h.Get("Cache-Control") != c.browser || h.Get("Cloudflare-CDN-Cache-Control") != c.edge || h.Get("Cache-Tag") != c.tagHdr {
			t.Errorf("class %d handle %q: %v", c.class, c.handle, h)
		}
		if _, ok := h["Cache-Tag"]; !ok && c.tagHdr != "" {
			t.Errorf("class %d: no Cache-Tag", c.class)
		}
	}

	rec := httptest.NewRecorder()
	PublicCache(rec, CacheHistory, "x_y_z")
	NoStoreHeaders(rec)
	if h := rec.Header(); h.Get("Cache-Control") != "no-store" || h.Get("Cloudflare-CDN-Cache-Control") != "" || h.Get("Cache-Tag") != "" {
		t.Errorf("NoStoreHeaders left %v", h)
	}
}
