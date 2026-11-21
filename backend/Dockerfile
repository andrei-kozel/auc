# Production image for the auc server (every role, ADR-0001).
# Base images are pinned by digest; Dependabot (docker ecosystem) proposes updates.
FROM golang:1.27.4-bookworm@sha256:4fa7c968ba93f1635670522dbb01a2c78150443e1385746924566079f36570ea AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/api ./cmd/api

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/api /api
# 8080 public HTTP (behind Caddy), 9091 metrics (internal network only).
EXPOSE 8080 9091
USER nonroot:nonroot
ENTRYPOINT ["/api"]
