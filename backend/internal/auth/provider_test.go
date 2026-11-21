package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"auc/backend/internal/auth/authtest"
)

// Callers waiting on a slow discovery give up on their own context, and the shared fetch
// still completes for later callers.
func TestDiscoverHonoursCallerContext(t *testing.T) {
	gate := make(chan struct{})
	srv := httptest.NewUnstartedServer(nil)
	fake, err := authtest.NewProvider("http://" + srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	inner := fake.Handler()
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-gate
		inner.ServeHTTP(w, r)
	})
	srv.Start()
	t.Cleanup(srv.Close)
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release) // before srv.Close, which waits for handlers

	p := NewOIDCProvider(TwitchConfig(fake.Issuer(), fake.ClientID, fake.ClientSecret, "http://localhost/cb", true))
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			start := time.Now()
			if _, _, err := p.discover(ctx); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("discover = %v, want DeadlineExceeded", err)
			}
			if d := time.Since(start); d > 2*time.Second {
				t.Errorf("discover returned after %v, ignoring the caller's context", d)
			}
		})
	}
	wg.Wait()

	release()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := p.discover(ctx); err != nil {
		t.Fatalf("discover after the provider answered: %v", err)
	}
}
