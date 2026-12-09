# auc

A live-auction platform for streamers. Viewers fund lots with channel points and donations, and the streamer picks a winner by top bid or with a weighted wheel. It is inspired by [pointauc.com](https://pointauc.com) and adds a public auction history, a streamer dashboard, AI link enrichment with rule scoring, and moderators.

## Project documents

| File | What it answers |
| --- | --- |
| [`SPEC.md`](SPEC.md) | What the product does: every feature, its behaviour and its rules |
| [`ROADMAP.md`](ROADMAP.md) | What we build, in which order, and the status of each story |
| [`docs/architecture/`](docs/architecture/) | How it is built: components, scaling, security, ADRs |
| [`docs/design-system.md`](docs/design-system.md) | UI tokens and components |

## Repository layout

```
.
├── SPEC.md, ROADMAP.md
├── docs/                       architecture, ADRs, design system, UI designs
├── backend/                    Go 1.27, one binary, roles api/worker/ingest (ADR-0001)
│   ├── cmd/api/                entry point: serve, migrate, admin grant, keygen, version
│   ├── internal/
│   │   ├── app/                wiring, ROLES, ordered drain on shutdown (ADR-0010)
│   │   ├── auction/            pure domain: commands, events, apply, undo, wheel (ADR-0004)
│   │   ├── auth/               Twitch OIDC login, sessions, handles (ADR-0011)
│   │   ├── config/             environment variables (see .env.example)
│   │   ├── httpapi/            router and route groups; dto/ = every JSON shape
│   │   ├── jobs/               River background jobs (worker role)
│   │   ├── migrations/         goose SQL migrations (+ River's schema)
│   │   ├── realtime/           WebSocket gateway on coder/websocket (ADR-0005)
│   │   └── platform/           db (pgx), crypto (AES-GCM key ring), httpx (middleware), obs (metrics)
│   └── tygo.yaml               generates frontend/src/shared/api/generated/*.ts
├── frontend/                   Vue 3 + TypeScript + Vite + Pinia + vue-i18n (en, ru)
│   └── src/
│       ├── features/           auth, auction, wheel, history, dashboard, moderation, integrations
│       └── shared/             api (http, ws, generated types), i18n, ui (design system)
├── .github/                    CI workflow and Dependabot
├── docker-compose.yml          local Postgres (Redis under the `scale` profile)
├── .env.example                every setting, documented
└── Makefile                    `make help`
```

## Getting started

Requirements: Go 1.27+, Node 22.18+ or 24.12+, Docker.

```bash
cp .env.example .env      # then fill in TWITCH_CLIENT_ID/SECRET (below) and ENCRYPTION_KEY (make keygen)
make dev                  # Postgres in Docker, the backend and Vite together; Ctrl-C stops both
```

Open <http://localhost:5173>. `make dev` starts Postgres 17, then the backend (it migrates and
serves the API on `HTTP_ADDR`, default `:8080`) and the Vite dev server, which proxies `/api` and
`/ws` to it. To run them in separate terminals instead: `make dev-deps`, then `make backend` in
one terminal and `make frontend` in another (each keeps running, so they cannot share one). The design system preview is at `/design-system` (dev builds only).

**Twitch login.** Create an application at <https://dev.twitch.tv/console/apps> with the OAuth
redirect URL `http://localhost:5173/api/v1/auth/twitch/callback`, and put its client id and secret
in `.env`. Without them the server starts, but login answers "unavailable". The same app needs two
more redirect URLs: `http://localhost:5173/api/v1/integrations/twitch/callback` for connecting
channel points and `http://localhost:5173/api/v1/moderators/twitch/callback` for importing a
channel's moderators (in production, `https://<your domain>/...` for all three).

**No Twitch app yet?** `make dev-login` runs a fake Twitch login on `127.0.0.1:5556` that
logs you in at once as `Cool_Streamer` (flags `-user` and `-id` change that). Put these in
`.env` instead of real credentials, then restart the backend:

```bash
TWITCH_ISSUER=http://127.0.0.1:5556
TWITCH_CLIENT_ID=test-client
TWITCH_CLIENT_SECRET=test-secret
```

The server refuses `TWITCH_ISSUER` when `ENV=prod`, so this cannot reach production.

**Ports already in use?** Everything is configurable in `.env`: `AUC_PG_PORT` (and the port in
`DATABASE_URL`) for Postgres, `HTTP_ADDR` for the API, and `AUC_API_URL` so Vite proxies to it.

### Useful targets

| Command | What it does |
| --- | --- |
| `make dev` | Postgres, backend and frontend together (Ctrl-C stops all) |
| `make test` | Go and Vitest unit tests (Go tests that need Postgres are skipped) |
| `make test-integration` | Every Go test against the compose Postgres, with `-race` |
| `make lint` | `go vet`, `gofmt` check, oxlint and ESLint (no auto-fix) |
| `make gen` | Regenerate the frontend API types after changing `internal/httpapi/dto` |
| `make ci` | Everything CI runs, locally |
| `make migrate`, `make migrate-status` | Apply or list migrations (the server also migrates on start) |
| `make keygen` | Print a new `ENCRYPTION_KEY` entry |
| `make docker` | Build the production image |

Make a user an admin (the only way; there is no API for it): `cd backend && go run ./cmd/api admin grant @handle`.

## Working agreement

- Stories in `ROADMAP.md` have IDs such as `M1-03`. Put the ID in branch names, commit messages and PR titles.
- A behaviour change updates `SPEC.md` in the same PR.
- An architectural decision gets an ADR in `docs/architecture/adr/`.
- A change to an API shape goes through `internal/httpapi/dto` and `make gen`; CI fails if the generated types are stale.
- `.claude/agents/` defines an architect agent (design reviews, ADRs) and a senior frontend agent.
