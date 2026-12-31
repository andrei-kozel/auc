package dto

import (
	"time"

	"auc/backend/internal/auction"
)

// The wheel (docs/architecture/m2-design.md §5–§7). The server draws every spin; clients
// animate exactly what it sent (rule W3), so a spin carries the full layout and timing.

// Spin is one drawn spin of the auction wheel or the own wheel list. Animate it with the
// formula of m2-design §2.4: from the rest position PrevStopPos/PrevTotal to StopPos/Total,
// starting at StartAtMs (server clock) for DurationMs. Slots[WinnerIndex] wins.
type Spin struct {
	ID          string         `json:"id"`
	Seq         int64          `json:"seq,omitempty"` // auction wheel: seq of its WheelSpun (wheel.confirm{spinSeq})
	Slots       []WheelSlot    `json:"slots"`
	Segments    []WheelSegment `json:"segments"` // drawing order; tiles [0, total)
	Total       int64          `json:"total"`
	StopPos     int64          `json:"stopPos"`
	WinnerIndex int            `json:"winnerIndex"`
	AtOrBelow   int64          `json:"atOrBelow"` // Σ weights of slots with weight ≤ the winner's
	PrevStopPos int64          `json:"prevStopPos"`
	PrevTotal   int64          `json:"prevTotal"` // 0 = no previous spin (rest angle 0)
	StartAtMs   int64          `json:"startAtMs"` // server clock, Unix ms
	DurationMs  int64          `json:"durationMs"`
	Dividing    int            `json:"dividing"`
	// Current: auction wheel — the spin may be confirmed (no lot weight changed since; the
	// `spin.current` op flips it); own list — the list has not changed since the spin.
	//
	// A round of a game: while the game may go on; its last round: while the game's winner is
	// still there and may be confirmed.
	Current bool `json:"current"`
	// Game and Round are set on a round of a wheel game. The slot hit drops out (dropout), or
	// takes the points of the others (battle); see WheelGame.
	Game  string `json:"game,omitempty"`
	Round int    `json:"round,omitempty"` // 1-based
	// Seal is the opened seal a verifiable result came from (with its seed): with a normal
	// spin, and with the last round of a game.
	Seal *Seal `json:"seal,omitempty"`
}

// WheelGame is a running or finished wheel game after its latest spin (m7-wheels-design §3).
// While that spin still turns, show the game as it was before it: a dropout round's lot
// (spin.slots[winnerIndex]) is still in, and a battle's lots still have the points of
// spin.slots. Of a dropout the winner is known only to the server until the end.
type WheelGame struct {
	ID     string `json:"id"`
	Format string `json:"format" tstype:"'dropout' | 'dropoutClassic' | 'battle'"`
	Group  int    `json:"group"`
	// Slots are the lots as the game started, in table order; an item's chance is
	// weight/total. Auction wheel: key = lot id; own list: key = its 1-based number, with name.
	Slots []WheelSlot `json:"slots"`
	Total int64       `json:"total"`
	// Left are the lots still in, with their current points (battle: with the points won).
	Left []WheelSlot `json:"left"`
	Out  []string    `json:"out"` // keys out of the game, first to last
	// Opened: the first Opened keys of Out went at once when the game started.
	Opened int `json:"opened"`
	Round  int `json:"round"`  // spins played
	Rounds int `json:"rounds"` // spins in the whole game
	// Current: more rounds may be spun, or the finished game's winner may be confirmed. False:
	// the lots changed, so undo that or start again. The game is over when Left has one lot.
	Current bool  `json:"current"`
	Seal    *Seal `json:"seal,omitempty"` // what the draws come from; no seed until the last round
}

// WheelRound moves a WheelGame on (op game.round).
type WheelRound struct {
	Left  []WheelSlot `json:"left"`
	Out   []string    `json:"out"` // keys that left in this round: append them
	Round int         `json:"round"`
}

// Seal is a ticket of verifiable random (m7-wheels-design §4). Its page is /tickets/{id}.
type Seal struct {
	ID   string `json:"id"`
	N    int    `json:"n"`              // number of the ticket in the auction, 1-based
	Hash string `json:"hash"`           // SHA-256 of the seed's 32 bytes, hex
	Seed string `json:"seed,omitempty"` // hex, once the result is out
}

// Ticket states.
const (
	TicketWaiting   = "waiting"   // made, not used yet
	TicketPlaying   = "playing"   // a game is on, or the wheel still turns: no seed yet
	TicketDone      = "done"      // the seed and the result are out
	TicketCancelled = "cancelled" // the game was given up; the seed is out
	TicketUnused    = "unused"    // the auction ended without using it
)

// WheelTicket answers GET /api/public/tickets/{id}: everything needed to repeat the draws
// (rules in m7-wheels-design §4). Lots have no names while the auction runs, or when the
// auction is not on the streamer's public page.
type WheelTicket struct {
	ID        string    `json:"id"`
	N         int       `json:"n"`
	State     string    `json:"state" tstype:"'waiting' | 'playing' | 'done' | 'cancelled' | 'unused'"`
	Hash      string    `json:"hash"`
	Seed      string    `json:"seed,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	// Draw is what was drawn; absent while waiting or playing.
	Draw *TicketDraw `json:"draw,omitempty"`
	// Tickets are all tickets of the auction by number, so repeated spins are visible.
	Tickets []TicketRef `json:"tickets"`
	Handle  string      `json:"handle,omitempty"`  // the streamer's public page, when it shows the auction
	Auction string      `json:"auction,omitempty"` // the auction id there
}

// TicketDraw is a spin or a game.
type TicketDraw struct {
	Format string       `json:"format" tstype:"'normal' | 'dropout' | 'dropoutClassic' | 'battle'"`
	Group  int          `json:"group,omitempty"`
	Show   int          `json:"show,omitempty"`
	Slots  []TicketSlot `json:"slots"`
	Out    []string     `json:"out"`              // games: keys out, first to last
	Winner string       `json:"winner,omitempty"` // key; absent when cancelled
	// Drawn are the numbers drawn, as decimal strings in the order of the draws (m7-wheels-design
	// §4); empty until the end.
	Drawn []string `json:"drawn"`
}

// TicketSlot is a lot as the draw started. Weight is a decimal string: it can be larger than
// a JavaScript number holds.
type TicketSlot struct {
	Key    string `json:"key"`
	Number int    `json:"number"`
	Name   string `json:"name,omitempty"`
	Weight string `json:"weight"`
}

// TicketRef names a ticket of the same auction.
type TicketRef struct {
	ID    string `json:"id"`
	N     int    `json:"n"`
	State string `json:"state" tstype:"'waiting' | 'playing' | 'done' | 'cancelled' | 'unused'"`
}

// WheelSlot is one slot of a spin. Auction wheel: Key is the lot id and there is no Name —
// show the lot's current name from the auction state (a lot deleted since: "—"); spins of
// up to 2,000 lots stay small and never change when a lot is renamed. Own list: Key is ""
// and Name is the item's name.
type WheelSlot struct {
	Key    string `json:"key"`
	Name   string `json:"name,omitempty"`
	Weight int64  `json:"weight"`
}

// WheelSegment is one drawn piece of slot Slot (m2-design §2.3): wheel positions
// [From, From+Len), drawn clockwise from From/Total·360°.
type WheelSegment struct {
	Slot  int   `json:"slot"`
	Piece int   `json:"piece"`
	From  int64 `json:"from"`
	Len   int64 `json:"len"`
}

// OwnWheel answers GET/PUT /api/v1/wheel: the streamer's own wheel list (one per streamer).
// Version 0 with no items means there is none (never saved, or expired). The list is deleted
// 30 days after its last change or spin (ExpiresAt).
type OwnWheel struct {
	Version   int                 `json:"version"`
	Items     []auction.WheelItem `json:"items"`
	Spin      *Spin               `json:"spin" tstype:"Spin | null,required"`      // the latest own spin
	Game      *WheelGame          `json:"game" tstype:"WheelGame | null,required"` // the latest own game, until the next normal spin
	ExpiresAt *time.Time          `json:"expiresAt,omitempty"`
}

// OwnWheelWrite is the body of PUT /api/v1/wheel: the whole list and the version it was read
// at (0 to create). A stale version is 409 conflict with the current version in
// ErrorBody.Seq. Items: ≤ 2,000, names 1..200 characters (lot-name rules), amount 1..10⁹.
type OwnWheelWrite struct {
	Version int                 `json:"version"`
	Items   []auction.WheelItem `json:"items"`
}

// OwnSpinRequest is the body of POST /api/v1/wheel/spin. ClientSpinID
// ([A-Za-z0-9_-]{1,64}) makes retries safe: the same id returns the same spin.
type OwnSpinRequest struct {
	Version      int    `json:"version"`
	ClientSpinID string `json:"clientSpinId"`
	// Game names the game whose next round is meant; when it is over or given up the answer is
	// spin_stale, not a normal spin.
	Game string `json:"game,omitempty"`
	// Start starts a game and plays its first round. Without it the next round of a running
	// game is played, else a normal spin.
	Start *OwnGameStart `json:"start,omitempty"`
}

// OwnGameStart is the options of a game on the own list, as in the wheel.start command.
type OwnGameStart struct {
	Format string `json:"format" tstype:"'dropout' | 'dropoutClassic' | 'battle'"`
	Group  int    `json:"group"`
	Show   int    `json:"show"`
}

// OwnSpinResult answers POST /api/v1/wheel/spin.
type OwnSpinResult struct {
	Spin Spin       `json:"spin"`
	Game *WheelGame `json:"game" tstype:"WheelGame | null,required"`
}
