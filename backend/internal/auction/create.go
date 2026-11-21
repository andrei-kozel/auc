package auction

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// BuiltinTypes are the built-in auction types; labels come from the client's i18n.
var BuiltinTypes = []string{"games", "movies", "series", "anime", "videos", "other"}

// CustomTypePrefix starts the key of a streamer-defined auction type.
const CustomTypePrefix = "custom:"

var customTypeID = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)

// CreateParams are the fields of a new auction. TypeLabel is required for a custom type
// (the engine copies it from the streamer's settings) and must be empty for a built-in one.
type CreateParams struct {
	ID, StreamerID, Name, Type, TypeLabel string
}

// Create returns the AuctionCreated event (seq 1) that starts an auction. The timer starts
// stopped at ctx.Rules.InitialMs.
func Create(p CreateParams, ctx DecideContext) (Event, error) {
	ctx = ctx.normalized()
	if p.ID == "" || p.StreamerID == "" {
		return Event{}, errorf(CodeInvalid, "auction id and streamer id are required")
	}
	name, err := cleanText("auction name", p.Name, MaxAuctionNameLength)
	if err != nil {
		return Event{}, err
	}
	typ, err := cleanType(p.Type, p.TypeLabel)
	if err != nil {
		return Event{}, err
	}
	payload := AuctionCreated{
		ID: p.ID, StreamerID: p.StreamerID, Name: name, Type: typ.Type, TypeLabel: typ.TypeLabel,
		CreatedAt: ctx.Now,
		Timer:     Timer{State: TimerStopped, RemainingMs: ctx.Rules.initialMs()},
	}
	return newEvent(1, payload, ctx), nil
}

// ValidateType checks an auction type and its label: a built-in key with an empty label, or
// "custom:<id>" (id [a-z0-9-]{1,40}) with a label of 1..40 characters.
func ValidateType(typ, label string) error {
	_, err := cleanType(typ, label)
	return err
}

func cleanType(typ, label string) (AuctionType, error) {
	if slices.Contains(BuiltinTypes, typ) {
		if strings.TrimSpace(label) != "" {
			return AuctionType{}, errorf(CodeInvalid, "built-in type %q takes no label", typ)
		}
		return AuctionType{Type: typ}, nil
	}
	id, ok := strings.CutPrefix(typ, CustomTypePrefix)
	if !ok || !customTypeID.MatchString(id) {
		return AuctionType{}, errorf(CodeInvalid, "unknown auction type %q", typ)
	}
	l, err := cleanText("type label", label, MaxTypeLabelLength)
	if err != nil {
		return AuctionType{}, err
	}
	return AuctionType{Type: typ, TypeLabel: l}, nil
}

// cleanText trims s and checks it is valid UTF-8, not empty and at most max runes.
func cleanText(what, s string, max int) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errorf(CodeInvalid, "%s is empty", what)
	}
	if !utf8.ValidString(s) {
		return "", errorf(CodeInvalid, "%s is not valid UTF-8", what)
	}
	if utf8.RuneCountInString(s) > max {
		return "", errorf(CodeInvalid, "%s is longer than %d characters", what, max)
	}
	return s, nil
}
