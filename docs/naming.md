# Product naming: candidates and domain check

Checked on 2026-11-17. Product: viewer-bid auction + weighted wheel SaaS for Twitch/Kick streamers (EN + RU UI).
Constraints: nothing like "pointauc"/"auc", no platform trademarks, ideally 10 letters or fewer, works as a verb on stream, no clash in Russian or Swedish slang.

## How domains were checked

- `whois` is not installed, so the first pass was DNS: `dig NS name.tld`. NXDOMAIN = probably free, NS records = taken.
- DNS gave false "free" results (`bidhype.com` and `bidzy.app` have no NS records but are registered), so every finalist was rechecked with a free registry lookup that sends only the domain name:
  - `.com`: Verisign RDAP (`rdap.verisign.com/com/v1/domain/NAME.com`). HTTP 200 = registered, 404 = not registered.
  - `.app`: Google Registry RDAP (`pubapi.registry.google/rdap/domain/NAME.app`). 200 / 404, as above.
  - `.gg`: the registry whois server over port 43 (`printf "NAME.gg\r\n" | nc whois.gg 43`). "NOT FOUND" = not registered. Checked that a registered name (`outbid.gg`) does return a record.
- "Available" means not registered right now. It does not cover premium pricing or registry reservations. Nothing was registered.

Result: almost every short `bid*`/`spin*` `.com` is already registered, most of them parked. `.gg` was free for every finalist, so the shortlist assumes `.gg` as the main domain and `.app` as backup.

## Shortlist

| # | Name | Rationale | Russian | .com | .gg | .app | Conflicts found |
|---|------|-----------|---------|------|-----|------|-----------------|
| 1 | **Bidspin** | Covers both winner modes in one word (bid, then spin). "Let's bidspin the next game." | Бидспин | taken | available | available | None found under this name |
| 2 | **Spinlot** | "Lot" is the normal auction word in both languages (лот), and "spin a lot" is a pun. "Spinlot the next movie." | Спинлот | taken | available | available | None found. Generic stream spin wheels exist (Streamlabs, StreamSpell) under other names |
| 3 | **Bidoff** | Built like "face-off": a bidding showdown. Easy to use as a verb: "Bidoff time!" | Бидофф | taken | available | available | None found |
| 4 | **Bidroll** | "Roll" suggests the wheel or dice. Short and punchy. | Бидролл | taken | available | available | None found |
| 5 | **Bidjar** | A tip jar for bids. Friendly, easy to picture as a logo. | Биджар | taken | available | available | None found |
| 6 | **Bidpot** | The pot of points that viewers fill. Means the same as "pott" in Swedish. | Бидпот | taken | available | available | Very close to **BidPit**, an iOS app for auctioning video games (risk of confusion) |
| 7 | **Bidstorm** | Implies hype and a flood of bids during a stream. | Бидшторм / Бидсторм | taken | available | available | None found. Bid Wars and Bid Master are unrelated mobile auction games |
| 8 | **Gavelspin** | Auction gavel + wheel. The only finalist whose **.com is free**. | Гавелспин | **available** | available | available | None found. 9 letters, and Russians may stumble over "gavel" (also how Havel is written in Russian, Гавел) |
| 9 | **Bidzy** | Shortest (5 letters), sounds cute, brandable. | Бидзи | taken | available | taken | "Bidzy: Make An Offer Button", a Shopify app (e-commerce, not streaming) |
| 10 | **Kruti** | Russian "крути!" means "spin it!", which is great for RU chat. Easy to say in English. | Крути | taken | available | available | Kruti Dev is a widely used Hindi font, and Kruti is a common Indian given name. Means nothing to English speakers |

Category note: auctions for streamers already exist as features of Streamloots and Blerp (Blerp offers "auctions and votes" on Kick). Neither uses any of the names above, but they are the competitors to position against.

## Considered and rejected

- **Outbid**: all of .com, .gg and .app are taken.
- **Bidlo / Bidon**: read as быдло ("rednecks", an insult) and бидон ("can"/slang) in Russian.
- **Gavelo**: in Russian it sounds close to говно ("shit").
- **Torgi** (торги, "auctions"): clashes with torgi.gov.ru, the Russian state auction portal.
- **Stavka** (ставка, "bet"): sounds like a gambling bookmaker, and stavka.app is taken.
- **Bidzilla**: plays on the Godzilla trademark.
- **Bidhype, Hypelot, Spinaroo, Bidnado, Lotik**: the .com is registered even though DNS made it look free, and the names are weaker.
- Many other `bid*`/`spin*`/`*wheel` variants (Bidwheel, Spinbid, Bidrush, Hotbid, Pickwheel, Votespin and so on): fine as names but weaker as verbs, or partly taken.

## Top 3

1. **Bidspin** (bidspin.gg + bidspin.app): the name describes the whole product (auction plus wheel), works as a verb, and reads the same in Cyrillic.
2. **Spinlot** (spinlot.gg + spinlot.app): "лот" is already the word Russian streamers use for auction items, so it fits the RU audience best.
3. **Bidoff** (bidoff.gg + bidoff.app): the strongest on-stream verb and only 6 letters.

If a .com is a hard requirement, **Gavelspin.com** is the only finalist with all three domains free, at the cost of being longer and harder to say in Russian. Before choosing a name, check the EUIPO/USPTO/Rospatent trademark registers. That was not done here.
