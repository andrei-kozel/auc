// Package engine runs live auctions: one actor goroutine per live auction owns its state,
// orders and commits commands as events, and streams them to subscribers as ops
// (ADR-0003, ADR-0004, ADR-0005; docs/architecture/m1-design.md §4, §6).
package engine
