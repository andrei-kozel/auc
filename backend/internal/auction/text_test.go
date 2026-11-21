package auction

import (
	"strings"
	"testing"
)

// Characters that must never reach a name: NUL, other C0, DEL, C1, bidi overrides/isolates.
var badNameChars = []string{"\x00", "\x01", "\t", "\n", "\r", "\x7f", "\u0085", "\u009b", "\u202a", "\u202e", "\u2066", "\u2069"}

func TestNameFieldsRejectControlAndBidiCharacters(t *testing.T) {
	h := newHarness(t)
	lot := h.addLot("A", 0)
	h.do(streamer, AddPendingBid{Nickname: "v", Amount: 1})
	pending := h.state.Pending[0].ID
	fields := map[string]func(string) Command{
		"lot.add name":         func(s string) Command { return AddLot{Name: s} },
		"lot.rename name":      func(s string) Command { return RenameLot{LotID: lot.ID, Name: s} },
		"queue.createLot name": func(s string) Command { return CreateLotFromBid{BidID: pending, Name: s} },
		"auction.rename name":  func(s string) Command { return RenameAuction{Name: s} },
		"auction.setType label": func(s string) Command {
			return SetAuctionType{Type: "custom:x", TypeLabel: s}
		},
		"lots.replace lot name": func(s string) Command {
			return ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonImport, Lots: []SavedLot{{Name: s}}}
		},
		"lots.replace source name": func(s string) Command {
			return ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonImport, SourceName: s, Lots: []SavedLot{{Name: "ok"}}}
		},
		"queue.add nickname": func(s string) Command { return AddPendingBid{Nickname: s, Amount: 1} },
	}
	for name, build := range fields {
		for _, bad := range badNameChars {
			if name == "queue.add nickname" && strings.TrimSpace(bad) == "" {
				continue // whitespace in nicknames is collapsed, not refused
			}
			if _, err := h.try(streamer, build("x"+bad+"y")); CodeOf(err) != CodeInvalid {
				t.Errorf("%s with %q: err = %v, want invalid", name, bad, err)
			}
		}
		if name == "queue.add nickname" {
			continue // an invisible-only nickname becomes Anonymous
		}
		for _, invisible := range []string{"\u200b", "\u200d\u2060", "\ufeff", "\u00ad"} {
			if _, err := h.try(streamer, build(" "+invisible+" ")); CodeOf(err) != CodeInvalid {
				t.Errorf("%s made of format characters %q: err = %v, want invalid", name, invisible, err)
			}
		}
	}
	// Format characters inside a visible name are kept (emoji ZWJ sequences).
	if ev := h.do(streamer, AddLot{Name: "👩\u200d💻 dev"}); ev[0].Payload.(LotAdded).Lot.Name != "👩\u200d💻 dev" {
		t.Fatal("ZWJ emoji changed")
	}
}

func TestNicknameStripsFormatCharacters(t *testing.T) {
	plain, plainKey, _ := NormalizeNickname("viewer_one")
	for _, raw := range []string{"viewer_one\u200b", "\ufeffviewer_one", "viewer\u00ad_one", "viewer_one\u200e"} {
		display, key, err := NormalizeNickname(raw)
		if err != nil || display != plain || key != plainKey {
			t.Errorf("NormalizeNickname(%q) = %q, %q, %v; want %q, %q", raw, display, key, err, plain, plainKey)
		}
	}
	if d, _, err := NormalizeNickname("\u200b\u200b"); err != nil || d != AnonymousNickname {
		t.Errorf("invisible-only nickname = %q, %v", d, err)
	}
	if d, _, _ := NormalizeNickname("a\u200b b"); d != "a b" {
		t.Errorf("collapsing after stripping = %q", d)
	}
}

func TestMessageRules(t *testing.T) {
	cases := []struct {
		in, want string
		bad      bool
	}{
		{"  line one\r\nline two\rthree\t4  ", "line one\nline two\nthree 4", false},
		{"silksong pls", "silksong pls", false},
		{"", "", false},
		{"nul\x00here", "", true},
		{"bell\x07", "", true},
		{"c1\u0085x", "", true},
		{"del\x7f", "", true},
		{"\xff", "", true},
		{"rlo \u202Egnp.exe", "", true}, // M1 review M2: bidi overrides and isolates
		{"lre\u202A", "", true},
		{"pdi\u2069", "", true},
		{"fsi\u2068x", "", true},
		{"rlm \u200F and zwj \u200D stay", "rlm \u200F and zwj \u200D stay", false}, // marks, not overrides
		{strings.Repeat("m", MaxMessageLength), strings.Repeat("m", MaxMessageLength), false},
		{strings.Repeat("m", MaxMessageLength+1), "", true},
	}
	for _, c := range cases {
		got, err := cleanMessage(c.in)
		if (err != nil) != c.bad || (!c.bad && got != c.want) {
			t.Errorf("cleanMessage(%q) = %q, %v; want %q, bad=%v", c.in, got, err, c.want, c.bad)
		}
	}
	h := newHarness(t)
	h.do(streamer, AddPendingBid{Nickname: "v", Message: "a\r\nb", Amount: 1})
	if len(h.texts) != 1 || h.texts[0].Message != "a\nb" {
		t.Fatalf("texts = %+v", h.texts)
	}
	if _, err := h.try(streamer, AddPendingBid{Nickname: "v", Message: "x\x00", Amount: 1}); CodeOf(err) != CodeInvalid {
		t.Fatalf("NUL message: err = %v", err)
	}
	if _, err := h.try(streamer, AddPendingBid{Nickname: "v", Message: "x\u202E", Amount: 1}); CodeOf(err) != CodeInvalid {
		t.Fatalf("bidi override in a message: err = %v", err)
	}
}

func TestLinkRules(t *testing.T) {
	good := []Link{
		{"steam", "https://store.steampowered.com/app/1145360"},
		{"tmdb", "HTTP://www.themoviedb.org/movie/1"},
		{"my_anime-list2", "https://myanimelist.net/anime/1?x=1#y"},
	}
	if out, err := cleanLinks(good); err != nil || len(out) != 3 {
		t.Fatalf("good links: %v", err)
	}
	bad := []Link{
		{"x", "javascript:alert(1)"},
		{"x", "data:text/html,hi"},
		{"x", "https://"},
		{"x", "https://:80"}, // M1 review L26: a port without a host
		{"x", "http://:443/path"},
		{"x", "https://@/x"},
		{"x", "https:///path"},
		{"x", "https:example.com"},
		{"x", "//example.com/x"},
		{"x", "ftp://example.com"},
		{"x", "https://exa mple.com"},
		{"x", "https://example.com/\x00"},
		{"x", "https://example.com/\u0085"},
		{"x", "https://example.com/" + strings.Repeat("a", MaxLinkURLLen)},
		{"", "https://example.com"},
		{"Steam", "https://example.com"},
		{"a b", "https://example.com"},
		{LinkKind(strings.Repeat("k", 33)), "https://example.com"},
		{"x\x00", "https://example.com"},
	}
	for _, l := range bad {
		if _, err := cleanLinks([]Link{l}); CodeOf(err) != CodeInvalid {
			t.Errorf("link %+v accepted", l)
		}
	}
}
