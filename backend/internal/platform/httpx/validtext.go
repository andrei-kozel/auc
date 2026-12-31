package httpx

import (
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// ValidText answers 400 to a path or query with a NUL or broken UTF-8. PostgreSQL refuses
// both in text, which would otherwise surface as a server error.
func ValidText(next http.Handler) http.Handler {
	ok := func(s string) bool { return utf8.ValidString(s) && !strings.ContainsRune(s, 0) }
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.RawQuery
		if q, err := url.QueryUnescape(query); err == nil {
			query = q // a broken escape is the handler's to refuse
		}
		if !ok(r.URL.Path) || !ok(query) {
			WriteError(w, http.StatusBadRequest, "invalid", "the address contains characters that are not text")
			return
		}
		next.ServeHTTP(w, r)
	})
}
