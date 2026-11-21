.PHONY: dev-deps backend frontend test lint build

dev-deps:            ## start Postgres and Redis
	docker compose up -d postgres redis

backend:             ## run the Go API on :8080
	cd backend && go run ./cmd/api

frontend:            ## run the Vue dev server (proxies /api and /ws to :8080)
	cd frontend && npm run dev

test:
	cd backend && go test ./...
	cd frontend && npm run test:unit -- --run

lint:
	cd backend && go vet ./...
	cd frontend && npm run lint

build:
	cd backend && go build -o bin/api ./cmd/api
	cd frontend && npm run build
