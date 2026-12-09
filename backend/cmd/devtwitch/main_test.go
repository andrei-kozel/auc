package main

import (
	"regexp"
	"testing"
)

func TestParseModerators(t *testing.T) {
	m, err := parseModerators("12345=Alice, 900002:bob;67890=carol;")
	if err != nil || len(m["12345"]) != 2 || len(m["67890"]) != 1 {
		t.Fatalf("= %v, %v", m, err)
	}
	if a := m["12345"][0]; a.Login != "alice" || a.DisplayName != "Alice" || a.ID != derivedModeratorID("alice") {
		t.Fatalf("alice = %+v", a)
	}
	if b := m["12345"][1]; b.ID != "900002" || b.Login != "bob" {
		t.Fatalf("bob = %+v", b)
	}
	numeric := regexp.MustCompile(`^[0-9]{1,32}$`)
	for _, list := range m {
		for _, u := range list {
			if !numeric.MatchString(u.ID) || u.ID == "12345" || u.ID == "67890" {
				t.Fatalf("id %q", u.ID)
			}
		}
	}
	if m, err := parseModerators(""); err != nil || len(m) != 0 {
		t.Fatalf("empty = %v, %v", m, err)
	}
	for _, bad := range []string{"nochannel", "1=x:alice", "1=:alice", "1=12:"} {
		if _, err := parseModerators(bad); err == nil {
			t.Fatalf("%q: want an error", bad)
		}
	}
}
