package httpx

import (
	"fmt"
	"testing"
	"time"
)

func TestKeyLimiter(t *testing.T) {
	now := time.Unix(1_000, 0)
	l := NewKeyLimiter(2*time.Second, 3)
	for i := range 3 {
		if ok, _ := l.Allow("u1", now); !ok {
			t.Fatalf("request %d of the burst refused", i+1)
		}
	}
	ok, wait := l.Allow("u1", now)
	if ok || wait <= 0 || wait > 2*time.Second {
		t.Fatalf("over the burst: ok=%v wait=%v", ok, wait)
	}
	if ok, _ := l.Allow("u2", now); !ok {
		t.Fatal("another key shares the bucket")
	}
	if ok, _ := l.Allow("u1", now.Add(2*time.Second)); !ok {
		t.Fatal("no token after one period")
	}
	if ok, _ := l.AllowN("u3", now, 4); ok {
		t.Fatal("AllowN above the burst allowed")
	}
	l.evict(now.Add(time.Hour))
	if len(l.buckets) != 0 {
		t.Fatalf("%d idle buckets kept", len(l.buckets))
	}
}

// M3 review M4: the table is bounded; a new key at the cap evicts an idle bucket first, else
// the least recently seen one, and is itself admitted.
func TestKeyLimiterIsBounded(t *testing.T) {
	now := time.Unix(1_000, 0)
	l := NewKeyLimiter(time.Second, 1)
	l.maxKeys = 3
	for i, k := range []string{"a", "b", "c"} {
		l.Allow(k, now.Add(time.Duration(i)*time.Second))
	}
	if ok, _ := l.Allow("d", now.Add(3*time.Second)); !ok {
		t.Fatal("a new key at the cap was refused")
	}
	if len(l.buckets) != 3 {
		t.Fatalf("%d buckets, want the cap (3)", len(l.buckets))
	}
	if _, kept := l.buckets["a"]; kept {
		t.Fatal("the least recently seen key was kept")
	}
	l.Allow("e", now.Add(10*time.Minute)) // every other bucket is idle by now
	if len(l.buckets) > 3 {
		t.Fatalf("%d buckets after a flood of new keys", len(l.buckets))
	}
	for i := range 1000 {
		l.Allow(fmt.Sprintf("k%d", i), now.Add(10*time.Minute))
	}
	if len(l.buckets) > 3 {
		t.Fatalf("%d buckets after a flood of new keys", len(l.buckets))
	}
}
