# Staging web image: the built SPA served by Caddy, which also proxies /api, /ws and /webhooks
# to the api container in the same Container App replica (localhost:8080). Build from the repo
# root: docker build -f deploy/staging/web.Dockerfile .
# Base images are pinned by digest like backend/Dockerfile.
FROM node:24-alpine@sha256:c20202e30389495313c0525dea9595a486ff2b09dda6bdf40bf95706e2498a54 AS build
WORKDIR /src
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY frontend/ ./
# CI has type-checked this commit already (the deploy runs after a green CI).
RUN npm run build-only

FROM caddy:2-alpine@sha256:003a97808e781aa9f7e75cc2f43d34d461099031faf5e20faefb9f61126836f0
COPY deploy/staging/Caddyfile /etc/caddy/Caddyfile
COPY --from=build /src/dist /srv
EXPOSE 8000
