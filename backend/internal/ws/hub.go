// Package ws will fan out live auction updates to connected clients.
// It is a placeholder until the architecture (docs/architecture) settles the
// WebSocket library and the cross-instance fan-out design.
package ws

import "log/slog"

// Hub tracks client connections per auction.
type Hub struct {
	logger *slog.Logger
}

// NewHub creates an empty hub.
func NewHub(logger *slog.Logger) *Hub {
	return &Hub{logger: logger}
}
