package history

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"auc/backend/internal/auction"
)

// MaxLotKeyBytes bounds a lot key (history_lots_key_len). A longer key is replaced by
// "sha256:" and the hex digest of the key.
const MaxLotKeyBytes = 300

// LotKey says which lots of different auctions are "the same lot" for popular lots
// (m5-design §2.3, PD5-24). Pure and deterministic:
//
//  1. A lot with links: the links sorted by (kind, url), the first whose URL parses as
//     http(s) with a host. Known stores reduce to an id ("steam:1030300", "mal:5114",
//     "shikimori:5114", "imdb:tt0111161", "tmdb:movie:550", "youtube:dQw4w9WgXcQ"); any other
//     URL becomes "url:" + host + path, with the scheme and host lower-cased, "www." and "m."
//     stripped from the host, a default port, the query (except v of youtube.com/watch), the
//     fragment and trailing slashes dropped.
//  2. Otherwise "name:" + the normalised name (NormalizeLotName); an empty result gives
//     "lot:" + the lot id, which never merges with another lot.
func LotKey(l auction.Lot) string {
	if k, ok := linkKey(l.Links); ok {
		return capKey(k)
	}
	if n := NormalizeLotName(l.Name); n != "" {
		return capKey("name:" + n)
	}
	return capKey("lot:" + l.ID)
}

// NormalizeLotName is the name part of a lot key: lower case (Unicode), NFKC, "ё" → "е",
// every run of characters that are not letters, digits or combining marks replaced by one
// space, trimmed.
func NormalizeLotName(name string) string {
	s := strings.ToLower(norm.NFKC.String(strings.ToLower(name)))
	s = strings.NewReplacer("ё", "е").Replace(s)
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) {
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			space = false
			b.WriteRune(r)
			continue
		}
		space = true
	}
	return b.String()
}

func capKey(k string) string {
	if len(k) <= MaxLotKeyBytes {
		return k
	}
	sum := sha256.Sum256([]byte(k))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func linkKey(links []auction.Link) (string, bool) {
	if len(links) == 0 {
		return "", false
	}
	sorted := slices.Clone(links)
	slices.SortStableFunc(sorted, func(a, b auction.Link) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.URL, b.URL))
	})
	for _, l := range sorted {
		if k, ok := urlKey(l.URL); ok {
			return k, true
		}
	}
	return "", false
}

var (
	steamPath     = regexp.MustCompile(`^/app/([0-9]+)(?:/|$)`)
	malPath       = regexp.MustCompile(`^/anime/([0-9]+)(?:/|$)`)
	shikimoriPath = regexp.MustCompile(`^/animes/[a-z]?([0-9]+)(?:-|/|$)`)
	imdbPath      = regexp.MustCompile(`^/title/(tt[0-9]+)(?:/|$)`)
	tmdbPath      = regexp.MustCompile(`^/(movie|tv)/([0-9]+)(?:-|/|$)`)
	youtubeID     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// urlKey normalises one URL; false when it is not an http(s) URL with a host.
func urlKey(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Opaque != "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	host = strings.TrimSuffix(host, ".")
	if host == "" {
		return "", false
	}
	for _, p := range []string{"www.", "m."} {
		host = strings.TrimPrefix(host, p)
	}
	if port := u.Port(); port != "" && !(scheme == "http" && port == "80") && !(scheme == "https" && port == "443") {
		host += ":" + port
	}
	path := strings.TrimRight(u.Path, "/")
	lowerPath := strings.ToLower(path)

	switch {
	case host == "store.steampowered.com":
		if m := steamPath.FindStringSubmatch(path); m != nil {
			return "steam:" + m[1], true
		}
	case host == "myanimelist.net":
		if m := malPath.FindStringSubmatch(path); m != nil {
			return "mal:" + m[1], true
		}
	case strings.HasPrefix(host, "shikimori."):
		if m := shikimoriPath.FindStringSubmatch(lowerPath); m != nil {
			return "shikimori:" + m[1], true
		}
	case host == "imdb.com":
		if m := imdbPath.FindStringSubmatch(lowerPath); m != nil {
			return "imdb:" + m[1], true
		}
	case host == "themoviedb.org":
		if m := tmdbPath.FindStringSubmatch(lowerPath); m != nil {
			return "tmdb:" + m[1] + ":" + m[2], true
		}
	case host == "youtu.be":
		if id := strings.TrimPrefix(path, "/"); youtubeID.MatchString(id) {
			return "youtube:" + id, true
		}
	case host == "youtube.com" && path == "/watch":
		if id := u.Query().Get("v"); youtubeID.MatchString(id) {
			return "youtube:" + id, true
		}
	}
	return "url:" + host + path, true
}
