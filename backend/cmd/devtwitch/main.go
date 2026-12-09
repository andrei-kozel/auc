// Command devtwitch is a fake Twitch for local development and QA (m3-design §10.1): the
// OpenID Connect login (it replaces cmd/devoidc), the channel-points connect consent, Helix
// custom rewards and redemptions, and EventSub webhook subscriptions with signed deliveries
// to the backend. Its control page (http://<addr>/) redeems rewards, resends messages,
// cancels or accepts redemptions "on Twitch", edits or deletes rewards, revokes the
// authorization and logs every Helix call, so the whole integration can be tried without an
// Affiliate channel.
//
// Development only: the server refuses TWITCH_ISSUER and TWITCH_API_URL overrides when
// ENV=prod.
//
//	go run ./cmd/devtwitch -addr 127.0.0.1:5556
//
// Moderators of a channel (for trying the moderator import) are seeded with -moderators
// "<channel id>=<login>,<login>;<channel id>=<login>", e.g.
//
//	go run ./cmd/devtwitch -moderators "12345=alice,bob;67890=carol"
//
// each moderator gets the id "mod-<login>" and the display name <login>; the connected channel
// needs the moderation:read scope (-scopes) for Get Moderators to answer.
//
// Then start the backend with the variables it prints (`make dev-login` / `make dev-twitch`).
package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"auc/backend/internal/twitch/twitchtest"
)

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// parseModerators reads "<channel id>=<login>,<login>;<channel id>=<login>".
func parseModerators(s string) (map[string][]twitchtest.User, error) {
	out := map[string][]twitchtest.User{}
	for _, part := range strings.Split(s, ";") {
		if strings.TrimSpace(part) == "" {
			continue
		}
		channel, logins, ok := strings.Cut(part, "=")
		channel = strings.TrimSpace(channel)
		if !ok || channel == "" {
			return nil, fmt.Errorf("%q: want <channel id>=<login>,<login>", part)
		}
		for _, l := range strings.Split(logins, ",") {
			if l = strings.TrimSpace(l); l != "" {
				out[channel] = append(out[channel], twitchtest.User{ID: "mod-" + strings.ToLower(l), Login: strings.ToLower(l), DisplayName: l})
			}
		}
	}
	return out, nil
}

// devEventSubSecret matches the backend's development default of TWITCH_EVENTSUB_SECRET.
const devEventSubSecret = "auc-dev-eventsub-secret"

func main() {
	addr := flag.String("addr", "127.0.0.1:5556", "listen address")
	user := flag.String("user", twitchtest.DefaultUserName, "display name of the account that logs in")
	id := flag.String("id", twitchtest.DefaultUserID, "Twitch user id of the account that logs in")
	channel := flag.String("channel", "", "Twitch user id authorised on connect (default: the login account; "+twitchtest.OtherUserID+" is a second channel)")
	affiliate := flag.Bool("affiliate", true, "whether the connected channel is Affiliate/Partner")
	scopes := flag.String("scopes", "", "comma-separated scopes to grant on connect (default: what is asked)")
	moderators := flag.String("moderators", "", `moderators per channel: "<channel id>=<login>,<login>;<channel id>=<login>" (ids are "mod-<login>")`)
	backend := flag.String("backend", "http://localhost:8080", "backend base URL, for the printed EventSub callback")
	allowRemote := flag.Bool("allow-remote", false, "listen on a non-loopback address (the fake has no authentication)")
	flag.Parse()
	if host, _, err := net.SplitHostPort(*addr); err != nil || !isLoopback(host) && !*allowRemote {
		log.Fatalf("devtwitch: -addr %q must be a loopback address (127.0.0.1, ::1 or localhost); "+
			"it is a development tool without authentication", *addr)
	}

	f, err := twitchtest.NewFake("http://"+*addr, twitchtest.Options{})
	if err != nil {
		log.Fatal(err)
	}
	if *id != twitchtest.DefaultUserID || *user != twitchtest.DefaultUserName {
		f.AddUser(twitchtest.User{ID: *id, Login: strings.ToLower(*user), DisplayName: *user, Affiliate: true})
	}
	f.SetLoginUser(*id)
	if *channel != "" {
		f.SetChannelUser(*channel)
	}
	ch := *channel
	if ch == "" {
		ch = *id
	}
	f.SetAffiliate(ch, *affiliate)
	if *scopes != "" {
		f.SetGrantScopes(strings.Split(*scopes, ","))
	}

	mods, err := parseModerators(*moderators)
	if err != nil {
		log.Fatalf("devtwitch: -moderators: %v", err)
	}
	for channel, list := range mods {
		f.SetModerators(channel, list)
	}

	base := "http://" + *addr
	fmt.Printf("Fake Twitch on %s (logs in as %q, id %s). Control page: %s/\n", base, *user, *id, base)
	fmt.Println("Start the backend with:")
	fmt.Printf("  TWITCH_ISSUER=%s TWITCH_API_URL=%s TWITCH_CLIENT_ID=%s TWITCH_CLIENT_SECRET=%s \\\n", f.Issuer(), f.APIURL(), f.ClientID, f.ClientSecret)
	fmt.Printf("  TWITCH_EVENTSUB_CALLBACK_URL=%s/webhooks/twitch TWITCH_EVENTSUB_SECRET=%s\n", strings.TrimRight(*backend, "/"), devEventSubSecret)
	srv := &http.Server{Addr: *addr, Handler: f.Handler(), ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.ListenAndServe())
}
