// Package settings stores the streamer's server-side settings (timer rules, display options,
// custom auction types; docs/architecture/m1-design.md §8.1). They live on the server because
// the auction actor applies the timer rules and a streamer uses several browsers. Theme,
// palette and hotkeys are browser-local and never reach this package.
package settings

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db"
)

// Bounds of the settings (§8.1).
const (
	MaxCustomTypes   = 20
	MaxTypeNameRunes = 40
	maxTimerMs       = int64(24 * time.Hour / time.Millisecond)
	maxStepMs        = int64(time.Hour / time.Millisecond)
	maxExtendMs      = int64(10 * time.Minute / time.Millisecond)
	minMs            = int64(time.Second / time.Millisecond)

	// Wheel (m2-design §7.2); the same bounds as auction.MinSpinMs/MaxSpinMs/MaxDividing.
	minSpinMs         = int64(1_000)
	maxSpinMs         = int64(60_000)
	maxDividing       = 8
	maxCenterImageURL = 2048
)

// CenterImageBuiltins are the ids of the built-in centre images; the frontend has one
// image per id.
var CenterImageBuiltins = []string{"logo", "star", "crown", "gift", "trophy", "dice"}

var customTypeID = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)

// Errors returned by the store.
var (
	// ErrHandleRequired: settings rows belong to streamers, so a user picks a handle first.
	ErrHandleRequired = errors.New("settings: the user has no handle yet")
)

// ConflictError means the client edited an old version.
type ConflictError struct{ Current int }

func (e *ConflictError) Error() string {
	return fmt.Sprintf("settings: version conflict (current %d)", e.Current)
}

// InvalidError lists every problem of a rejected PUT.
type InvalidError struct{ Problems []string }

func (e *InvalidError) Error() string { return "settings: " + strings.Join(e.Problems, "; ") }

// Defaults returns the settings of a streamer who never saved any (version 0).
func Defaults() dto.Settings {
	off := dto.ExtendRule{Enabled: false, Ms: 30_000}
	return dto.Settings{
		Version: 0,
		Timer: dto.TimerSettings{
			InitialMs: 600_000, StepMs: 60_000,
			ExtendOnNewLot: off, ExtendOnLeaderChange: off, ExtendOnBid: off,
			SkipAboveMs: 120_000,
		},
		Display: dto.DisplaySettings{
			ShowChances: true, HideAmounts: false, Pinning: true,
			QueueSort: "oldest", LotSort: "amount",
		},
		AuctionTypes: []dto.CustomAuctionType{},
		Wheel: dto.WheelSettings{
			Duration:    dto.WheelDuration{Mode: dto.WheelDurationFixed, FixedMs: 12_000, MinMs: 8_000, MaxMs: 16_000},
			Dividing:    1,
			CenterImage: dto.CenterImage{Kind: dto.CenterImageBuiltin, Builtin: "logo"},
			Format:      dto.WheelFormatNormal, Group: auction.DefaultGameGroup, Show: auction.DefaultGameShow,
			RoundMs: auction.DefaultRoundMs, AutoNext: true,
		},
		// "When matches" by default (m3-design §11, decision 2).
		Bids: dto.BidsSettings{AutoAdd: dto.AutoAddWhenMatches, NameFrom: dto.NameFromMessage},
	}
}

// Validate returns an *InvalidError listing every problem, or nil. It also normalises
// whitespace in custom type names.
func Validate(s *dto.Settings) error {
	var p []string
	rng := func(name string, v, lo, hi int64) {
		if v < lo || v > hi {
			p = append(p, fmt.Sprintf("%s must be between %d and %d", name, lo, hi))
		}
	}
	t := s.Timer
	rng("timer.initialMs", t.InitialMs, minMs, maxTimerMs)
	rng("timer.stepMs", t.StepMs, minMs, maxStepMs)
	rng("timer.extendOnNewLot.ms", t.ExtendOnNewLot.Ms, minMs, maxExtendMs)
	rng("timer.extendOnLeaderChange.ms", t.ExtendOnLeaderChange.Ms, minMs, maxExtendMs)
	rng("timer.extendOnBid.ms", t.ExtendOnBid.Ms, minMs, maxExtendMs)
	rng("timer.skipAboveMs", t.SkipAboveMs, 0, maxTimerMs)
	switch s.Display.QueueSort {
	case "oldest", "newest", "lowest", "highest":
	default:
		p = append(p, "display.queueSort must be oldest, newest, lowest or highest")
	}
	switch s.Display.LotSort {
	case "amount", "number":
	default:
		p = append(p, "display.lotSort must be amount or number")
	}
	if s.AuctionTypes == nil {
		s.AuctionTypes = []dto.CustomAuctionType{}
	}
	if len(s.AuctionTypes) > MaxCustomTypes {
		p = append(p, fmt.Sprintf("at most %d custom auction types", MaxCustomTypes))
	}
	seen := map[string]bool{}
	for i := range s.AuctionTypes {
		ct := &s.AuctionTypes[i]
		ct.Name = strings.Join(strings.Fields(ct.Name), " ")
		if !customTypeID.MatchString(ct.ID) {
			p = append(p, fmt.Sprintf("auctionTypes[%d].id must match [a-z0-9-]{1,40}", i))
		} else if seen[ct.ID] {
			p = append(p, fmt.Sprintf("auctionTypes[%d].id %q is used twice", i, ct.ID))
		}
		seen[ct.ID] = true
		// The auction's own rules for a type label (m1-design §12): an auction cannot be
		// created with a name the domain refuses, and NUL would fail the jsonb insert.
		if n := utf8.RuneCountInString(ct.Name); n == 0 || n > MaxTypeNameRunes || !utf8.ValidString(ct.Name) {
			p = append(p, fmt.Sprintf("auctionTypes[%d].name must be 1 to %d characters", i, MaxTypeNameRunes))
		} else if err := auction.ValidateType(auction.CustomTypePrefix+"x", ct.Name); err != nil {
			p = append(p, fmt.Sprintf("auctionTypes[%d].name: %s", i, domainMessage(err)))
		}
	}
	p = append(p, validateWheel(&s.Wheel)...)
	switch s.Bids.AutoAdd {
	case dto.AutoAddAlways, dto.AutoAddWhenMatches, dto.AutoAddNever:
	default:
		p = append(p, "bids.autoAdd must be always, whenMatches or never")
	}
	switch s.Bids.NameFrom {
	case dto.NameFromMessage, dto.NameFromUsername:
	default:
		p = append(p, "bids.nameFrom must be message or username")
	}
	// streamer_settings.version is a Postgres integer, and a save adds 1.
	if s.Version < 0 || s.Version >= math.MaxInt32 {
		p = append(p, fmt.Sprintf("version must be between 0 and %d", math.MaxInt32-1))
	}
	if len(p) > 0 {
		return &InvalidError{Problems: p}
	}
	return nil
}

// domainMessage is the message of an *auction.Error (safe to show), else the error text.
func domainMessage(err error) string {
	var de *auction.Error
	if errors.As(err, &de) {
		return de.Msg
	}
	return err.Error()
}

// validateWheel checks the wheel section (m2-design §7.2) and returns its problems.
func validateWheel(w *dto.WheelSettings) []string {
	var p []string
	rng := func(name string, v, lo, hi int64) {
		if v < lo || v > hi {
			p = append(p, fmt.Sprintf("%s must be between %d and %d", name, lo, hi))
		}
	}
	d := w.Duration
	switch d.Mode {
	case dto.WheelDurationFixed, dto.WheelDurationRandom:
	default:
		p = append(p, "wheel.duration.mode must be fixed or random")
	}
	rng("wheel.duration.fixedMs", d.FixedMs, minSpinMs, maxSpinMs)
	rng("wheel.duration.minMs", d.MinMs, minSpinMs, maxSpinMs)
	rng("wheel.duration.maxMs", d.MaxMs, max(minSpinMs, d.MinMs), maxSpinMs)
	rng("wheel.dividing", int64(w.Dividing), 1, maxDividing)
	// A tab from before the games sends none of these.
	w.Format = cmp.Or(w.Format, dto.WheelFormatNormal)
	w.Group = cmp.Or(w.Group, auction.DefaultGameGroup)
	w.Show = cmp.Or(w.Show, auction.DefaultGameShow)
	w.RoundMs = cmp.Or(w.RoundMs, auction.DefaultRoundMs)
	switch w.Format {
	case dto.WheelFormatNormal, string(auction.FormatDropout), string(auction.FormatDropoutClassic), string(auction.FormatBattle):
	default:
		p = append(p, "wheel.format must be normal, dropout, dropoutClassic or battle")
	}
	rng("wheel.group", int64(w.Group), auction.MinGameGroup, auction.MaxGameGroup)
	rng("wheel.show", int64(w.Show), auction.MinGameShow, auction.MaxGameShow)
	rng("wheel.roundMs", w.RoundMs, auction.MinRoundMs, auction.MaxRoundMs)
	ci := &w.CenterImage
	switch ci.Kind {
	case dto.CenterImageNone, dto.CenterImageBuiltin, dto.CenterImageURL:
	default:
		p = append(p, "wheel.centerImage.kind must be none, builtin or url")
	}
	if ci.Kind == dto.CenterImageBuiltin && ci.Builtin == "" {
		ci.Builtin = "logo"
	}
	if ci.Builtin != "" && !slices.Contains(CenterImageBuiltins, ci.Builtin) {
		p = append(p, "wheel.centerImage.builtin must be one of "+strings.Join(CenterImageBuiltins, ", "))
	}
	if ci.Kind == dto.CenterImageURL && ci.URL == "" {
		p = append(p, "wheel.centerImage.url is required for kind url")
	}
	if ci.URL != "" {
		if msg := CheckImageURL(ci.URL); msg != "" {
			p = append(p, "wheel.centerImage.url "+msg)
		} else if i := strings.IndexByte(ci.URL, ':'); i >= 0 {
			// The scheme is case-insensitive; store it lowercase so clients can match "https://".
			ci.URL = "https" + ci.URL[i:]
		}
	}
	return p
}

// CheckImageURL validates a centre image URL and returns why it is refused, or "". The
// server never fetches it (no SSRF surface); the rules keep it a plain https link that a
// browser loads as an image: parsed, scheme https, a host, no userinfo, at most 2,048
// characters, no whitespace, control or invisible format characters (m2-design §7.2).
func CheckImageURL(raw string) string {
	if len(raw) > maxCenterImageURL {
		return fmt.Sprintf("must be at most %d characters", maxCenterImageURL)
	}
	if !utf8.ValidString(raw) || strings.ContainsFunc(raw, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	}) {
		return "must not contain whitespace or control characters"
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "is not a valid URL"
	}
	switch {
	case !strings.EqualFold(u.Scheme, "https"):
		return "must start with https://"
	case u.Opaque != "" || u.Host == "" || u.Hostname() == "":
		return "must name a host"
	case u.User != nil:
		return "must not contain a user name or password"
	}
	return ""
}

// TimerRules maps the settings to the rules the auction actor applies; a disabled rule is 0.
func TimerRules(s dto.Settings) auction.TimerRules {
	rule := func(r dto.ExtendRule) int64 {
		if !r.Enabled {
			return 0
		}
		return r.Ms
	}
	return auction.TimerRules{
		InitialMs:              s.Timer.InitialMs,
		ExtendOnNewLotMs:       rule(s.Timer.ExtendOnNewLot),
		ExtendOnLeaderChangeMs: rule(s.Timer.ExtendOnLeaderChange),
		ExtendOnBidMs:          rule(s.Timer.ExtendOnBid),
		SkipAboveMs:            s.Timer.SkipAboveMs,
	}
}

// WheelRules maps the wheel settings to the rules a spin is drawn with: a fixed duration is
// MinMs == MaxMs.
func WheelRules(s dto.Settings) auction.WheelRules {
	d := s.Wheel.Duration
	r := auction.WheelRules{MinMs: d.FixedMs, MaxMs: d.FixedMs, Dividing: s.Wheel.Dividing,
		RoundMs: s.Wheel.RoundMs, Verifiable: s.Wheel.Verifiable}
	if d.Mode == dto.WheelDurationRandom {
		r.MinMs, r.MaxMs = d.MinMs, d.MaxMs
	}
	return r
}

// IntakeRules maps the bids section to the rules the auction actor applies to incoming paid
// bids (m3-design §2.2, §4.4). Unknown values (a row that predates validation) fall back to
// the defaults.
func IntakeRules(s dto.Settings) auction.IntakeRules {
	r := auction.IntakeRules{AutoAdd: auction.AutoAdd(s.Bids.AutoAdd), NameFrom: auction.NameFrom(s.Bids.NameFrom)}
	switch r.AutoAdd {
	case auction.AutoAddAlways, auction.AutoAddWhenMatches, auction.AutoAddNever:
	default:
		r.AutoAdd = auction.AutoAdd(Defaults().Bids.AutoAdd)
	}
	switch r.NameFrom {
	case auction.NameFromMessage, auction.NameFromUsername:
	default:
		r.NameFrom = auction.NameFrom(Defaults().Bids.NameFrom)
	}
	return r
}

// CustomTypeLabel returns the name of custom type id ("custom:<id>" without the prefix).
func CustomTypeLabel(s dto.Settings, id string) (string, bool) {
	for _, t := range s.AuctionTypes {
		if t.ID == id {
			return t.Name, true
		}
	}
	return "", false
}

// Store is the SQL behind streamer_settings.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore returns a Store on pool.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// Get returns the streamer's settings; defaults with version 0 when none are stored. Fields
// missing from a stored row (added after it was written) get their defaults.
func (s *Store) Get(ctx context.Context, streamerID string) (dto.Settings, error) {
	var (
		version int
		raw     []byte
	)
	err := s.pool.QueryRow(ctx, `SELECT version, settings FROM streamer_settings WHERE streamer_id = $1`, streamerID).Scan(&version, &raw)
	if db.IsNoRows(err) {
		return Defaults(), nil
	}
	if err != nil {
		return dto.Settings{}, fmt.Errorf("settings: load: %w", err)
	}
	out := Defaults()
	if err := json.Unmarshal(raw, &out); err != nil {
		return dto.Settings{}, fmt.Errorf("settings: decode stored settings: %w", err)
	}
	if out.AuctionTypes == nil {
		out.AuctionTypes = []dto.CustomAuctionType{}
	}
	out.Version = version
	return out, nil
}

// Put validates and stores in if in.Version is the stored version, and returns the stored
// settings with the next version. Errors: *InvalidError, *ConflictError, ErrHandleRequired.
func (s *Store) Put(ctx context.Context, streamerID string, in dto.Settings) (dto.Settings, error) {
	if err := Validate(&in); err != nil {
		return dto.Settings{}, err
	}
	body := in
	body.Version = 0
	raw, err := json.Marshal(stored(body))
	if err != nil {
		return dto.Settings{}, err
	}
	var version int
	if in.Version == 0 {
		err = s.pool.QueryRow(ctx, `
			INSERT INTO streamer_settings (streamer_id, version, settings, updated_at)
			SELECT user_id, 1, $2, now() FROM streamers WHERE user_id = $1
			ON CONFLICT (streamer_id) DO NOTHING
			RETURNING version`, streamerID, raw).Scan(&version)
	} else {
		err = s.pool.QueryRow(ctx, `
			UPDATE streamer_settings SET version = version + 1, settings = $3, updated_at = now()
			WHERE streamer_id = $1 AND version = $2
			RETURNING version`, streamerID, in.Version, raw).Scan(&version)
	}
	if db.IsNoRows(err) {
		cur, gerr := s.Get(ctx, streamerID)
		if gerr != nil {
			return dto.Settings{}, gerr
		}
		if cur.Version == 0 {
			// Nothing stored yet: either there is no handle (no streamers row to insert
			// for), or the client sent a version that never existed.
			var streamer bool
			if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM streamers WHERE user_id = $1)`, streamerID).Scan(&streamer); err != nil {
				return dto.Settings{}, fmt.Errorf("settings: check handle: %w", err)
			}
			if !streamer {
				return dto.Settings{}, ErrHandleRequired
			}
		}
		return dto.Settings{}, &ConflictError{Current: cur.Version}
	}
	if err != nil {
		return dto.Settings{}, fmt.Errorf("settings: store: %w", err)
	}
	in.Version = version
	return in, nil
}

// stored is the JSON kept in streamer_settings.settings: dto.Settings without the version.
type storedSettings struct {
	Timer        dto.TimerSettings       `json:"timer"`
	Display      dto.DisplaySettings     `json:"display"`
	AuctionTypes []dto.CustomAuctionType `json:"auctionTypes"`
	Wheel        dto.WheelSettings       `json:"wheel"`
	Bids         dto.BidsSettings        `json:"bids"`
}

func stored(s dto.Settings) storedSettings {
	return storedSettings{Timer: s.Timer, Display: s.Display, AuctionTypes: s.AuctionTypes, Wheel: s.Wheel, Bids: s.Bids}
}
