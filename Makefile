# Local development and CI entry points. `make help` lists targets.
# Settings come from .env (copy .env.example); every variable is exported to the recipes.
# make, not a shell, reads .env: in a value `$` starts a make variable reference (write `$$`
# for a literal one) and `#` starts a comment (write `\#`); the spaces before a trailing
# comment stay in the value, so comments go on their own line. Quotes do not help; they become
# part of the value. A secret containing either is silently changed, so generate keys with
# `make keygen` (base64, safe) or export such values from the shell instead.
-include .env
export

AUC_PG_PORT ?= 5432
AUC_TEST_DATABASE_URL ?= postgres://auc:auc@localhost:$(AUC_PG_PORT)/auc?sslmode=disable
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
GO_LDFLAGS := -X main.version=$(VERSION)

.PHONY: help dev dev-deps dev-login dev-twitch backend frontend migrate migrate-status gen test test-integration \
        lint vuln build docker keygen ci ci-backend ci-frontend

help: ## list targets
	@grep -hE '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | sed 's/:.*## /\t/' | column -t -s "$$(printf '\t')"

dev: dev-deps ## start Postgres, the backend and the frontend together; Ctrl-C stops all
	@trap 'trap - INT TERM; kill 0; wait' INT TERM; \
	(cd backend && go run -ldflags "$(GO_LDFLAGS)" ./cmd/api) & \
	(cd frontend && npm run dev) & \
	wait

dev-deps: ## start Postgres (add `--profile scale` in docker compose for Redis)
	docker compose up -d --wait postgres

backend: ## run the Go server (all roles) with .env
	cd backend && go run -ldflags "$(GO_LDFLAGS)" ./cmd/api

dev-login: ## fake Twitch (login, channel points, EventSub) on :5556 for local use without a Twitch app (see README)
	cd backend && go run ./cmd/devtwitch -addr 127.0.0.1:5556

dev-twitch: ## the same fake Twitch; prints the backend env for channel points (flags: ARGS="-affiliate=false")
	cd backend && go run ./cmd/devtwitch -addr 127.0.0.1:5556 $(ARGS)

frontend: ## run the Vite dev server (proxies /api and /ws to AUC_API_URL)
	cd frontend && npm run dev

migrate: ## apply database migrations
	cd backend && go run ./cmd/api migrate up

migrate-status: ## list database migrations
	cd backend && go run ./cmd/api migrate status

gen: ## regenerate frontend API types from the Go DTOs
	cd backend && go tool tygo generate

test: ## unit tests (Go tests needing Postgres are skipped)
	cd backend && go test ./...
	cd frontend && npm run test:unit -- --run

test-integration: dev-deps ## all Go tests against the compose Postgres, with the race detector
	cd backend && AUC_TEST_DATABASE_URL='$(AUC_TEST_DATABASE_URL)' go test -race -shuffle=on -count=1 ./...

lint: ## go vet, gofmt check and frontend linters (no auto-fix)
	cd backend && go vet ./... && test -z "$$(gofmt -l .)" || (gofmt -l . && false)
	cd frontend && npm run lint:ci

vuln: ## scan Go dependencies for known vulnerabilities
	cd backend && go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...

build: ## build the server binary and the frontend bundle
	cd backend && go build -trimpath -ldflags "-s -w $(GO_LDFLAGS)" -o bin/api ./cmd/api
	cd frontend && npm run build

docker: ## build the production image
	docker build --build-arg VERSION=$(VERSION) -t auc-api:$(VERSION) backend

keygen: ## print a new ENCRYPTION_KEY entry
	@cd backend && go run ./cmd/api keygen k1

ci: ci-backend ci-frontend ## run what CI runs (needs the compose Postgres)

ci-backend: dev-deps
	cd backend && go mod tidy -diff
	cd backend && go tool tygo generate && git diff --exit-code -- ../frontend/src/shared/api/generated
	cd backend && go vet ./... && test -z "$$(gofmt -l .)"
	cd backend && AUC_TEST_DATABASE_URL='$(AUC_TEST_DATABASE_URL)' go test -race -shuffle=on -count=1 ./...
	$(MAKE) vuln

ci-frontend:
	cd frontend && npm ci && npm audit --audit-level=high && npm run lint:ci && npm run type-check && npm run test:unit -- --run && npm run build-only
