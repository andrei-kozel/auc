package db

import (
	"testing"
	"time"
)

// M0 L9 (nit in the M1 review): sub-millisecond timeouts round up instead of becoming "0"
// (no timeout), and negative ones are refused.
func TestMillis(t *testing.T) {
	for d, want := range map[time.Duration]string{
		5 * time.Second: "5000", time.Millisecond: "1", 500 * time.Microsecond: "1",
		1500 * time.Microsecond: "2", 0: "0",
	} {
		if got, err := millis(d); err != nil || got != want {
			t.Errorf("millis(%s) = %q, %v; want %q", d, got, err, want)
		}
	}
	if _, err := millis(-time.Second); err == nil {
		t.Error("negative timeout accepted")
	}
}
