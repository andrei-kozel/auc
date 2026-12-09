package profanity

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// Budget (m5-design §6.2): Clean ≤ 5 µs for a 64-rune nickname. Run with
//
//	go test -run '^$' -bench . -benchmem ./internal/profanity/
var benchInputs = map[string]string{
	"clean_latin":    "xXx_ProGamer_2007_the_best_streamer_on_twitch_tv_ever_xXx_123456",
	"clean_cyrillic": "Великий_Стример_Всех_Времён_и_Народов_Смотрите_Каждый_Вечер_7777",
	"dirty_mixed":    "f.u.c.k_this_сyкa_и_нахуй_всё_это_sh1t_motherfucker_блять_!!!!!!",
	"split_letters":  "a b c d e f g h i j k l m n o p q r s t u v w x y z a b c d e f ",
}

func BenchmarkClean64(b *testing.B) {
	f := Default()
	for name, in := range benchInputs {
		if n := utf8.RuneCountInString(in); n != 64 {
			b.Fatalf("%s has %d runes, want 64", name, n)
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = f.Clean(in)
			}
		})
	}
}

// BenchmarkCleanLotName is one 200-rune lot name; a 2,000-lot detail page costs 2,000 of
// these (budget ≤ 20 ms, m5-design §6.2).
func BenchmarkCleanLotName(b *testing.B) {
	f := Default()
	in := strings.Repeat("Hollow Knight: Silksong ", 9)[:200]
	b.ReportAllocs()
	for b.Loop() {
		_ = f.Clean(in)
	}
}
