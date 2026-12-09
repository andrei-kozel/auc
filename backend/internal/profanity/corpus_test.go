package profanity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// TestCorpus is the acceptance corpus of m5-design §6.2: every line of a *_mask.txt file
// must change and keep its length; every line of a *_pass.txt file must stay as it is.
// Each file holds at least 150 cases.
func TestCorpus(t *testing.T) {
	f := Default()
	for _, file := range []string{"en_mask.txt", "en_pass.txt", "ru_mask.txt", "ru_pass.txt"} {
		t.Run(file, func(t *testing.T) {
			b, err := os.ReadFile(filepath.Join("testdata", file))
			if err != nil {
				t.Fatal(err)
			}
			lines := readLines(b)
			if len(lines) < 150 {
				t.Errorf("%s has %d cases, want at least 150", file, len(lines))
			}
			mask := strings.HasSuffix(file, "_mask.txt")
			for _, line := range lines {
				got := f.Clean(line)
				switch {
				case mask && got == line:
					t.Errorf("not masked: %q", line)
				case mask && utf8.RuneCountInString(got) != utf8.RuneCountInString(line):
					t.Errorf("masking changed the length: %q → %q", line, got)
				case !mask && got != line:
					t.Errorf("false positive: %q → %q", line, got)
				}
			}
		})
	}
}
