package dto

import (
	"time"

	"auc/backend/internal/auction"
)

// Saves hold a lot table only: names, totals, types, links, pins and locks. No bid records
// and no nicknames, so they hold no viewer data (docs/architecture/m1-design.md §8.2).

// Save kinds.
const (
	SaveKindNamed    = "named"    // ≤ 50 per streamer, unique name (case-insensitive), writable
	SaveKindAutosave = "autosave" // the table before the last clear/load, or the final table at end; read-only
	SaveKindSafety   = "safety"   // the previous content of an overwritten or deleted named save; read-only
)

// MaxNamedSaves is the number of named saves a streamer may keep.
const MaxNamedSaves = 50

// SaveSummary is a save without its lots (GET /api/v1/saves).
type SaveSummary struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"` // named | autosave | safety
	Name        string    `json:"name"`
	AuctionType string    `json:"auctionType"`
	TypeLabel   string    `json:"typeLabel"`
	LotCount    int       `json:"lotCount"`
	Total       int64     `json:"total"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// SaveList answers GET /api/v1/saves: named saves by name, then the autosave and safety
// slots when they exist.
type SaveList struct {
	Items []SaveSummary `json:"items"`
}

// Save is a save with its lot table (GET /api/v1/saves/{id}). To load it, send
// lots.replace{mode, reason: "load", sourceName: name, lots}.
type Save struct {
	SaveSummary `tstype:",extends"`
	Lots        []auction.SavedLot `json:"lots"`
}

// SaveWriteRequest is the body of POST /api/v1/saves and PUT /api/v1/saves/{id}: a name and
// exactly one of lots (an imported table) or fromAuctionId (the current table of one of
// your auctions).
type SaveWriteRequest struct {
	Name          string             `json:"name"`
	Lots          []auction.SavedLot `json:"lots,omitempty"`
	FromAuctionID string             `json:"fromAuctionId,omitempty"`
}

// LotsFile is the exported .json file (client-side export and import, §8.3).
type LotsFile struct {
	Format      string             `json:"format"`  // "auc.lots"
	Version     int                `json:"version"` // 1
	ExportedAt  time.Time          `json:"exportedAt"`
	Name        string             `json:"name"`
	AuctionType string             `json:"auctionType"`
	TypeLabel   string             `json:"typeLabel,omitempty"`
	Lots        []auction.SavedLot `json:"lots"`
}

// LotsFile format constants.
const (
	LotsFileFormat  = "auc.lots"
	LotsFileVersion = 1
)
