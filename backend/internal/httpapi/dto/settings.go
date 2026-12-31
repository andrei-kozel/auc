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
	Wheel        WheelSettings       `json:"wheel"`
	// Bids decides what happens to an integration's bid when it arrives (m3-design §2.2).
	// A PUT without it keeps the stored section, as for Wheel.
	Bids BidsSettings `json:"bids"`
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

// WheelSettings drive the wheel (docs/architecture/m2-design.md §7.2). Duration and dividing
// are read when a spin is drawn and recorded in it.
type WheelSettings struct {
	Duration    WheelDuration `json:"duration"`
	Dividing    int           `json:"dividing"` // 1..8, default 1 (off)
	CenterImage CenterImage   `json:"centerImage"`
	// Wheel games (docs/architecture/m7-wheels-design.md §6). An empty or zero value is the
	// default.
	Format   string `json:"format" tstype:"'normal' | 'dropout' | 'dropoutClassic' | 'battle'"` // default normal; preselected on the wheel page
	Group    int    `json:"group"`                                                              // battle: lots per duel, 2..4, default 2
	Show     int    `json:"show"`                                                               // lots left when the spins begin, 2..50, default 10
	RoundMs  int64  `json:"roundMs"`                                                            // a round of a game, 2000..60000, default 5000
	AutoNext bool   `json:"autoNext"`                                                           // the tab that started a game spins its next rounds by itself, default true
	HideOut  bool   `json:"hideOut"`                                                            // lots that dropped out leave the list, default false
	// Verifiable: draws come from a sealed seed anyone can check afterwards (§4), default false.
	// Lot totals are public on the ticket page.
	Verifiable bool `json:"verifiable"`
}

// WheelFormatNormal is the wheel that picks the winner in one spin; the other values of
// WheelSettings.Format are the games of auction.Format.
const WheelFormatNormal = "normal"

// Wheel duration modes.
const (
	WheelDurationFixed  = "fixed"
	WheelDurationRandom = "random"
)

// WheelDuration is how long a spin takes. Fixed uses FixedMs; random draws a duration in
// [MinMs, MaxMs] per spin on the server. The fields of the other mode are kept.
type WheelDuration struct {
	Mode    string `json:"mode"`    // fixed | random, default fixed
	FixedMs int64  `json:"fixedMs"` // 1000..60000, default 12000
	MinMs   int64  `json:"minMs"`   // random: 1000..60000, default 8000
	MaxMs   int64  `json:"maxMs"`   // random: MinMs..60000, default 16000
}

// Centre image kinds.
const (
	CenterImageNone    = "none"
	CenterImageBuiltin = "builtin"
	CenterImageURL     = "url"
)

// CenterImage is drawn in the wheel's hub. A URL (https only) is never fetched by the server
// and is rendered only by privileged clients (the streamer's tabs).
type CenterImage struct {
	Kind    string `json:"kind"`              // none | builtin | url, default builtin
	Builtin string `json:"builtin,omitempty"` // logo | star | crown | gift | trophy | dice, default logo
	URL     string `json:"url,omitempty"`     // kind url: https, ≤ 2048 characters
}

// Auto-add strategies of BidsSettings.AutoAdd.
const (
	AutoAddAlways      = "always"      // join the lot with the same name, or create one
	AutoAddWhenMatches = "whenMatches" // join the lot with the same name, else the queue
	AutoAddNever       = "never"       // always the queue
)

// Name sources of BidsSettings.NameFrom.
const (
	NameFromMessage  = "message"  // the viewer's text
	NameFromUsername = "username" // the viewer's display name
)

// BidsSettings are the intake rules for bids from integrations (docs/architecture/m3-design.md
// §2.2, §7.2). Redemptions that arrive with no live auction are always refunded; there is no
// setting for that.
type BidsSettings struct {
	AutoAdd  string `json:"autoAdd"`  // always | whenMatches | never, default whenMatches
	NameFrom string `json:"nameFrom"` // message | username, default message
}
