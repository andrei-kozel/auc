# auc

A live-auction platform for streamers. Viewers fund lots with channel points and donations, and the streamer picks a winner by top bid or with a weighted wheel. It is inspired by [pointauc.com](https://pointauc.com) and adds a public auction history, a streamer dashboard, AI link enrichment with rule scoring, and moderators.

## Project documents

| File | What it answers |
| --- | --- |
| [`SPEC.md`](SPEC.md) | What the product does: every feature, its behaviour and its rules |
| [`ROADMAP.md`](ROADMAP.md) | What we build, in which order, and the status of each story |
| [`docs/architecture/`](docs/architecture/) | How it is built: components, scaling, security, ADRs |

## Repository layout

```
.
├── SPEC.md              functional specification (source of truth for behaviour)
├── ROADMAP.md           milestones, stories, status, open questions
├── docs/
│   └── architecture/    architecture, capacity, security, ADRs
├── backend/             Go API + WebSocket server
│   ├── cmd/api/         entry point
│   └── internal/        config, httpapi, auction (domain), ws
├── frontend/            Vue 3 + TypeScript + Vite + Pinia
│   └── src/
│       ├── features/    auction, wheel, history, dashboard, moderation, integrations
│       └── shared/      api types, ui, lib
├── docker-compose.yml   local Postgres and Redis
└── Makefile
```

## Getting started

Requirements: Go 1.27+, Node 22+, Docker.

```bash
make dev-deps   # Postgres + Redis in Docker
make backend    # API on http://localhost:8080 (GET /healthz)
make frontend   # Vue dev server; proxies /api and /ws to the backend
make test       # Go and Vitest tests
```

## Working agreement

- Stories in `ROADMAP.md` have IDs such as `M1-03`. Put the ID in branch names and PR titles.
- A behaviour change updates `SPEC.md` in the same PR.
- An architectural decision gets an ADR in `docs/architecture/adr/`.
- `.claude/agents/architect.md` defines an architect agent for design reviews and new ADRs.
