package auction

import (
	"encoding/json"
	"flag"
	"os"
	"strings"
	"testing"
	"unicode/utf8"
)

var updateNameKeys = flag.Bool("update-namekey", false, "rewrite the keys in testdata/namekey.json from LotNameKey")

// nameKeyInputs are the shared vectors (m3-design §2.1): LotNameKey defines each key, the
// frontend's nameKey test reads the same file.
var nameKeyInputs = []string{
	"Silksong", "silksong", "SILKSONG", " Silksong ", "  Silksong  ", " x ", "\tSilksong\n", "\n\t x \r\n",
	"Hollow Knight: Silksong", "hollow  knight", "  Mixed CaSe Name ",
	"Ведьмак 3", "ВЕДЬМАК 3", " ведьмак 3 ", "Ёлки", "ЁЛКИ-ПАЛКИ", "Witcher Ведьмак", "  WITCHER ВЕДЬМАК  ",
	"Ångström", "ÉCOLE", "Straße", "ΑΘΗΝΑ ΠΟΛΗ", "ΟΔΟΣ", "日本語のゲーム", "ゼルダの伝説",
	"Pokémon", "POKÉMON  ", "\u00a0Non-breaking\u00a0", "\u3000Ideographic space\u3000",
	"\u0085x", "\uFEFFx", "x\uFEFF", "İstanbul", "Çağ", "Emoji 🎮 Game", "123", "A", " ", "",
}

// TestLotNameKeyVectors checks testdata/namekey.json ([{input, key}]) against LotNameKey;
// -update-namekey rewrites it from nameKeyInputs.
func TestLotNameKeyVectors(t *testing.T) {
	const path = "testdata/namekey.json"
	type vector struct {
		Input string `json:"input"`
		Key   string `json:"key"`
	}
	if *updateNameKeys {
		out := make([]vector, len(nameKeyInputs))
		for i, in := range nameKeyInputs {
			out[i] = vector{Input: in, Key: LotNameKey(in)}
		}
		raw, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(raw, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cases []vector
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != len(nameKeyInputs) {
		t.Fatalf("%s has %d vectors, nameKeyInputs %d; run go test -run TestLotNameKeyVectors -update-namekey", path, len(cases), len(nameKeyInputs))
	}
	for i, c := range cases {
		if c.Input != nameKeyInputs[i] {
			t.Fatalf("vector %d is %q, want %q; regenerate the file", i, c.Input, nameKeyInputs[i])
		}
		if got := LotNameKey(c.Input); got != c.Key {
			t.Errorf("LotNameKey(%q) = %q, want %q", c.Input, got, c.Key)
		}
	}
	// The cases where JavaScript's trim/toLowerCase differ are pinned here, so a change to
	// LotNameKey that drifts towards either side is noticed.
	for in, want := range map[string]string{"\u0085x": "x", "\uFEFFx": "x", "x\uFEFF ": "x", "İstanbul": "istanbul", "ΟΔΟΣ": "οδοσ"} {
		if got := LotNameKey(in); got != want {
			t.Errorf("LotNameKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCleanIncomingMessage(t *testing.T) {
	long := strings.Repeat("я", MaxMessageLength+10)
	cases := []struct{ in, want string }{
		{"", ""},
		{"  hello  ", "hello"},
		{"line1\r\nline2\rline3", "line1\nline2\nline3"},
		{"a\tb", "a b"},
		{"nul\x00byte", "nulbyte"},
		{"bell\x07 and esc\x1b[31m", "bell and esc[31m"},
		{"c1\u0085ctl", "c1ctl"},
		{"bidi \u202Eevil\u202C done", "bidi evil done"},
		{"isolate \u2066x\u2069", "isolate x"},
		{"bad \xff utf8", "bad � utf8"},
		{"zero\u200Bwidth stays", "zero\u200Bwidth stays"},
		{"Ведьмак 3", "Ведьмак 3"},
		{"\n\n  padded \n", "padded"},
		{long, strings.Repeat("я", MaxMessageLength)},
	}
	for _, c := range cases {
		got := CleanIncomingMessage(c.in)
		if got != c.want {
			t.Errorf("CleanIncomingMessage(%q) = %q, want %q", c.in, got, c.want)
		}
		if _, err := cleanMessage(got); err != nil {
			t.Errorf("CleanIncomingMessage(%q) = %q, which queue.add refuses: %v", c.in, got, err)
		}
	}
}

func TestCleanIncomingNickname(t *testing.T) {
	cases := []struct{ display, login, want string }{
		{"Viewer_One", "viewer_one", "Viewer_One"},
		{"", "viewer_one", "viewer_one"},
		{"   ", "viewer_one", "viewer_one"},
		{"\u200B", "viewer_one", "viewer_one"},
		{"evil\u202Ename", "login2", "evilname"}, // format characters are dropped, not refused
		{"ctl\x01name", "login3", "login3"},
		{"bad\xffutf8", "login4", "login4"},
		{"  spaced   out  ", "x", "spaced out"},
		{"", "", AnonymousNickname},
		{"\u202E", "\x00", AnonymousNickname},
		{"Ведьмак", "witcher", "Ведьмак"},
		{strings.Repeat("n", MaxNicknameLength+5), "x", strings.Repeat("n", MaxNicknameLength)},
	}
	for _, c := range cases {
		got := CleanIncomingNickname(c.display, c.login)
		if got != c.want {
			t.Errorf("CleanIncomingNickname(%q, %q) = %q, want %q", c.display, c.login, got, c.want)
		}
		if utf8.RuneCountInString(got) > MaxNicknameLength {
			t.Errorf("CleanIncomingNickname(%q, %q) is too long", c.display, c.login)
		}
	}
}

func TestRefundable(t *testing.T) {
	if !Refundable(SourceTwitch) || Refundable(SourceManual) || Refundable(SourceDonationAlerts) || Refundable(SourceDonatePay) {
		t.Fatal("only Twitch channel points are refundable")
	}
}

func TestSettleGroups(t *testing.T) {
	paid := func(id, inbox string, amount int64) Bid {
		return Bid{ID: id, InboxID: inbox, Amount: amount, Source: SourceTwitch, PlacedBy: "auto"}
	}
	manual := func(id string, amount int64) Bid { return Bid{ID: id, Amount: amount, Source: SourceManual} }
	s := Auction{
		Lots: []Lot{
			{ID: "A", Bids: []Bid{paid("a1", "r1", 100), manual("am", 50)}, Total: 150},
			{ID: "B", Bids: []Bid{paid("b1", "r2", 150)}, Total: 150},                         // tied first
			{ID: "C", Bids: []Bid{paid("c1", "r3", 10), paid("c2", "r4", 5)}, Total: 15},      // other
			{ID: "D", Bids: []Bid{paid("d1", "r5", 20), paid("d2", "r2", 1)}, Total: 21},      // r2 part: other
			{ID: "E", Bids: []Bid{paid("e1", "r6", 40), paid("e2", "r3", 60)}, Total: 100},    // winner by wheel
			{ID: "F", Bids: []Bid{{ID: "legacy", Amount: 3, Source: SourceTwitch}}, Total: 3}, // no inbox id
		},
		Winner: &Winner{LotID: "E", Method: EndWheel},
	}
	got := SettleGroups(s)
	want := map[string]SettleFlags{
		"r1": {First: true},
		"r2": {First: true},
		"r3": {Winner: true}, // one split part in the winner lot
		"r4": {},
		"r5": {},
		"r6": {Winner: true},
	}
	if len(got) != len(want) {
		t.Fatalf("SettleGroups = %v, want %v", got, want)
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("SettleGroups[%s] = %+v, want %+v", k, got[k], w)
		}
	}

	// No winner (ended with method none): nobody is the winner, the top lots are still first.
	s.Winner = &Winner{Method: EndNone}
	if g := SettleGroups(s); g["r3"].Winner || g["r6"].Winner || !g["r1"].First {
		t.Fatalf("no winner: %v", g)
	}
	// Locked lots count by their effective amount: a lock can make a small lot first.
	s.Lots[2].LockedBP = ptr(9_000)
	if g := SettleGroups(s); !g["r4"].First || g["r1"].First {
		t.Fatalf("locked lot C should be the only first: %v", g)
	}
	// Nothing in lots: empty.
	if g := SettleGroups(Auction{}); len(g) != 0 {
		t.Fatalf("empty auction: %v", g)
	}
}
