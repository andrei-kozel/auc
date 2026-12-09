package main

import "testing"

func TestParseModerators(t *testing.T) {
	m, err := parseModerators("12345=Alice, bob;67890=carol;")
	if err != nil || len(m["12345"]) != 2 || len(m["67890"]) != 1 {
		t.Fatalf("= %v, %v", m, err)
	}
	if a := m["12345"][0]; a.ID != "mod-alice" || a.Login != "alice" || a.DisplayName != "Alice" {
		t.Fatalf("alice = %+v", a)
	}
	if m, err := parseModerators(""); err != nil || len(m) != 0 {
		t.Fatalf("empty = %v, %v", m, err)
	}
	if _, err := parseModerators("nochannel"); err == nil {
		t.Fatal("want an error")
	}
}
