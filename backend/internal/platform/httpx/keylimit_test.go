package httpx

import (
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
