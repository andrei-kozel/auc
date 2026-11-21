// Command devoidc is a fake Twitch login for local development, so the app can be run and
// tried without registering a Twitch application. It consents immediately and logs you in as
// the user given by -user and -id.
//
// Development only: the server refuses TWITCH_ISSUER overrides when ENV=prod.
//
//	go run ./cmd/devoidc -addr 127.0.0.1:5556 -user Cool_Streamer -id 12345
//
// then start the server with the variables it prints (or `make dev-login`).
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"time"

	"auc/backend/internal/auth/authtest"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:5556", "listen address")
	user := flag.String("user", "Cool_Streamer", "display name returned as preferred_username")
	id := flag.String("id", "12345", "Twitch user id returned as sub")
	flag.Parse()

	p, err := authtest.NewProvider("http://" + *addr)
	if err != nil {
		log.Fatal(err)
	}
	p.SetUser(*id, *user)

	fmt.Printf("Fake Twitch login on http://%s (logs in as %q, id %s). Start the server with:\n", *addr, *user, *id)
	fmt.Printf("  TWITCH_ISSUER=http://%s TWITCH_CLIENT_ID=%s TWITCH_CLIENT_SECRET=%s\n", *addr, p.ClientID, p.ClientSecret)
	srv := &http.Server{Addr: *addr, Handler: p.Handler(), ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.ListenAndServe())
}
