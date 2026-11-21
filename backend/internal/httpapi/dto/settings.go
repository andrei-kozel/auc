package dto

// Settings are the streamer's server-side settings (GET/PUT /api/v1/settings,
// docs/architecture/m1-design.md §8.1). PUT sends the Version it read; a stale version is a
// 409 conflict with the current version in ErrorBody.Seq. GET without a stored row returns
// the defaults with version 0. Theme, palette and hotkeys are browser-local, not here.
type Settings struct {
	Version      int                 `json:"version"`
	Timer        TimerSettings       `json:"timer"`
	Display      DisplaySettings     `json:"display"`
	AuctionTypes []CustomAuctionType `json:"auctionTypes"` // ≤ 20
}

// TimerSettings drive the auction timer. Durations are in milliseconds.
type TimerSettings struct {
	InitialMs            int64      `json:"initialMs"`            // 1 s..24 h, default 600000
	StepMs               int64      `json:"stepMs"`               // 1 s..1 h, default 60000 (client ± buttons)
	ExtendOnNewLot       ExtendRule `json:"extendOnNewLot"`       // default off, 30 s
	ExtendOnLeaderChange ExtendRule `json:"extendOnLeaderChange"` // default off, 30 s
	ExtendOnBid          ExtendRule `json:"extendOnBid"`          // default off, 30 s
	SkipAboveMs          int64      `json:"skipAboveMs"`          // 0..24 h, 0 = never skip, default 120000
	ShowTotalTime        bool       `json:"showTotalTime"`
}

// ExtendRule is one auto-extend rule. Ms is kept while the rule is disabled.
type ExtendRule struct {
	Enabled bool  `json:"enabled"`
	Ms      int64 `json:"ms"` // 1 s..10 min
}

// DisplaySettings change how the board looks; the server only stores them.
type DisplaySettings struct {
	ShowChances bool   `json:"showChances"` // default true
	HideAmounts bool   `json:"hideAmounts"` // default false
	Pinning     bool   `json:"pinning"`     // default true
	QueueSort   string `json:"queueSort"`   // oldest|newest|lowest|highest, default oldest
	LotSort     string `json:"lotSort"`     // amount|number, default amount
}

// CustomAuctionType is a streamer-defined auction type, used as "custom:<id>".
type CustomAuctionType struct {
	ID   string `json:"id"`   // [a-z0-9-]{1,40}, unique
	Name string `json:"name"` // 1..40 characters
}
