package enrich

import "testing"

func TestCleanMessage(t *testing.T) {
	for in, want := range map[string]string{
		"@bob Сталкер 2 давай":                  "Сталкер 2 давай",
		"cyberpunk 2077":                        "cyberpunk 2077",
		"1984":                                  "1984",
		"fifa 2004 2005 2006":                   "fifa 2004 2005 2006",
		"+46 70 123 45 67":                      "",
		"звони 8 (912) 345-67-89 half-life":     "звони half-life",
		"a@b.se":                                "",
		"mail me at a.b+c@example.com: stray":   "mail me at : stray",
		"@bob":                                  "",
		"  много \n\t пробелов ":                "много пробелов",
		"https://evil.example/x hades":          "hades",
		"www.evil.example/x hades":              "hades",
		"https://store.steampowered.com/app/1/": "https://store.steampowered.com/app/1/",
		"https://www.imdb.com/title/tt1/ pls":   "https://www.imdb.com/title/tt1/ pls",
		// The query and fragment can carry anything; only the store path stays.
		"https://store.steampowered.com/app/1/?u=bob#me":        "https://store.steampowered.com/app/1/",
		"https://store.steampowered.com@evil.example/app/1":     "",
		"https://user:pw@store.steampowered.com/app/1":          "",
		"https://store.steampowered.com.evil.example/app/1 abc": "abc",
	} {
		if got := CleanMessage(in); got != want {
			t.Errorf("CleanMessage(%q) = %q, want %q", in, got, want)
		}
	}
}
