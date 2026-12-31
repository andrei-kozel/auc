package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/realtime"
	"auc/backend/internal/settings"
)

// The engine's public API (m1-design §4.2). Access (m4-design §6.1): the auction's streamer,
// and their moderators within their grants (access, grants.go).

var clientCmdIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// attempts bounds the retries when an actor stops between lookup and use (idle unload,
// end, fence): the next attempt activates a fresh actor or finds the auction ended.
const attempts = 3

func streamerActor(userID string) auction.Actor {
	return auction.Actor{Kind: auction.ActorStreamer, ID: userID, Permissions: auction.AllPermissions}
}

func endedError() error {
	return &auction.Error{Code: auction.CodeEnded, Msg: "the auction has ended"}
}

// Create starts a new live auction for the user (m1-design §5, M1-01/M1-09).
func (e *Engine) Create(ctx context.Context, userID string, req dto.CreateAuctionRequest) (dto.AuctionSummary, error) {
	ok, err := e.st.hasHandle(ctx, userID)
	if err != nil {
		return dto.AuctionSummary{}, err
	}
	if !ok {
		return dto.AuctionSummary{}, ErrHandleRequired
	}
	sett, err := e.settings.Get(ctx, userID)
	if err != nil {
		return dto.AuctionSummary{}, err
	}
	label := ""
	if id, custom := strings.CutPrefix(req.Type, auction.CustomTypePrefix); custom {
		if label, ok = settings.CustomTypeLabel(sett, id); !ok {
			return dto.AuctionSummary{}, &auction.Error{Code: auction.CodeInvalid, Msg: "unknown custom auction type " + id}
		}
	}
	dctx := auction.DecideContext{
		Now: e.now(), Actor: streamerActor(userID), Entitlements: e.opts.Entitlements,
		Rules: settings.TimerRules(sett), NewID: e.opts.NewID, Random: e.opts.Random,
		Wheel: settings.WheelRules(sett),
	}
	ev, err := auction.Create(auction.CreateParams{
		ID: e.opts.NewID(), StreamerID: userID, Name: req.Name, Type: req.Type, TypeLabel: label,
	}, dctx)
	if err != nil {
		return dto.AuctionSummary{}, err
	}
	var s auction.Auction
	if err := s.ApplyInPlace(ev); err != nil {
		return dto.AuctionSummary{}, fmt.Errorf("engine: apply AuctionCreated: %w", err)
	}
	sum := auction.SummaryOf(s)
	if err := e.st.create(ctx, sum, ev); err != nil {
		return dto.AuctionSummary{}, err
	}
	e.logger.Info("auction created", "auction", sum.ID, "streamer", userID)
	e.auctionChanged(userID, sum.ID, auction.StatusLive)
	return summaryFromState(sum), nil
}

// Current returns the user's live auction, or nil.
func (e *Engine) Current(ctx context.Context, userID string) (*dto.AuctionSummary, error) {
	r, err := e.st.liveSummary(ctx, userID)
	if err != nil || r == nil {
		return nil, err
	}
	out := summaryDTO(*r)
	return &out, nil
}

// cursor is the position in the ended-auction list.
type cursor struct {
	EndedAt time.Time
	ID      string
}

// List returns the user's ended auctions, newest first.
func (e *Engine) List(ctx context.Context, userID, rawCursor string, limit int) (dto.AuctionList, error) {
	if limit <= 0 {
		return dto.AuctionList{}, badRequest("limit must be positive") // M1 review L14
	}
	var after *cursor
	if rawCursor != "" {
		c, err := decodeCursor(rawCursor)
		if err != nil {
			return dto.AuctionList{}, badRequest("invalid cursor")
		}
		after = &c
	}
	rows, err := e.st.endedPage(ctx, userID, after, limit+1)
	if err != nil {
		return dto.AuctionList{}, err
	}
	out := dto.AuctionList{Items: []dto.AuctionSummary{}}
	for i, r := range rows {
		if i == limit {
			last := rows[limit-1]
			out.NextCursor = encodeCursor(cursor{EndedAt: *last.EndedAt, ID: last.ID})
			break
		}
		out.Items = append(out.Items, summaryDTO(r))
	}
	return out, nil
}

func encodeCursor(c cursor) string {
	return base64.RawURLEncoding.EncodeToString([]byte(c.EndedAt.UTC().Format(time.RFC3339Nano) + "|" + c.ID))
}

// maxCursor bounds a cursor: an RFC 3339 time, "|" and a UUID, base64url (review nit).
const maxCursor = 128

func decodeCursor(s string) (cursor, error) {
	if len(s) > maxCursor {
		return cursor{}, errors.New("cursor too long")
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return cursor{}, err
	}
	at, id, ok := strings.Cut(string(raw), "|")
	if !ok || !uuidPattern.MatchString(id) {
		return cursor{}, errors.New("bad cursor")
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return cursor{}, err
	}
	return cursor{EndedAt: t, ID: id}, nil
}

// Submit runs one command through the auction's actor and returns after it is committed
// (m1-design §4.3). A cancelled request may still commit; retry with the same clientCmdId.
func (e *Engine) Submit(ctx context.Context, userID, auctionID string, req dto.CommandRequest) (dto.CommandResult, error) {
	res, err := e.submit(ctx, userID, auctionID, req)
	if isRollback(req.Type) {
		e.m.rollbacks.WithLabelValues(ErrorCode(err)).Inc()
	}
	return res, err
}

func (e *Engine) submit(ctx context.Context, userID, auctionID string, req dto.CommandRequest) (dto.CommandResult, error) {
	if !clientCmdIDPattern.MatchString(req.ClientCmdID) {
		return dto.CommandResult{}, badRequest("clientCmdId must match [A-Za-z0-9_-]{1,64}")
	}
	if req.ExpectSeq < 0 {
		return dto.CommandResult{}, badRequest("expectSeq must not be negative")
	}
	cmd, err := auction.DecodeCommand(req.Type, req.Payload)
	if err != nil {
		e.m.command(err)
		return dto.CommandResult{}, err
	}
	prechecked, bound := false, false
	for range attempts {
		if e.drainFlag.Load() {
			return dto.CommandResult{}, ErrUnavailable
		}
		a, _, who, err := e.getRetry(ctx, auctionID, userID)
		if errors.Is(err, errEnded) {
			return dto.CommandResult{}, endedError()
		}
		if err != nil {
			return dto.CommandResult{}, e.m.refused(forbiddenCommand, err)
		}
		// Commands that create participants are validated against the current state first,
		// so a rejected command leaves no participant row behind (review finding 9).
		if refs := auction.ParticipantRefs(cmd); len(refs) > 0 && !prechecked {
			err := e.precheck(ctx, a, who, userID, req.ClientCmdID, req.ExpectSeq, cmd, len(refs))
			if errors.Is(err, errActorGone) {
				continue
			}
			if err != nil {
				e.m.command(err)
				return dto.CommandResult{}, e.m.refused(forbiddenCommand, err) // answered here, never in the batch
			}
			prechecked = true
		}
		// A rollback gets the history it needs, read outside the actor (m4-design §6.4).
		if toSeq, ok := auction.HistoryNeeded(cmd); ok && !bound {
			bc, err := e.bindHistory(ctx, a, who, userID, req.ClientCmdID, cmd, toSeq)
			if errors.Is(err, errActorGone) {
				continue
			}
			if err != nil {
				e.m.command(err)
				return dto.CommandResult{}, err
			}
			cmd, bound = bc, true
		}
		env, err := e.prepare(ctx, a, who, userID, req, cmd)
		if err != nil {
			return dto.CommandResult{}, err
		}
		select {
		case <-a.done:
			continue // stopped between lookup and send: activate again
		default:
		}
		select {
		case a.mailbox <- env:
		default:
			e.m.command(ErrBusy)
			return dto.CommandResult{}, ErrBusy
		}
		select {
		case r := <-env.reply:
			return r.res, r.err
		case <-ctx.Done():
			return dto.CommandResult{}, ctx.Err()
		case <-a.done:
			select {
			case r := <-env.reply: // replied just before stopping
				return r.res, r.err
			default:
			}
			// Not processed: every processed envelope is answered before the actor stops,
			// and leftovers are not (they are retried here, so a command racing an idle
			// unload or the end of the auction gets a fresh actor or 409 ended).
		}
	}
	return dto.CommandResult{}, ErrUnavailable
}

// selfParticipant is a user's own manual participant, cached per streamer and user for
// cacheTTL.
type selfParticipant struct {
	id, nickname string
	at           time.Time
}

// placeholderParticipant stands in for participants during a precheck.
const placeholderParticipant = "00000000-0000-7000-8000-000000000000"

// precheck decides cmd against the current state with placeholder participants and
// discards the result; it only reports whether the command would be rejected. A retry of a
// command the actor already answered (idempotency hit) is not prechecked: the actor returns
// the original answer, even when the state has moved on, e.g. to MaxBids (M1 review M5).
// It checks expectSeq and decides with the actor's intake rules like the actor does, so a
// command the actor would refuse creates no participant (M3 review L4). who is the user as
// access resolved them (advisory: the batch resolves the sender again by the actor's grants).
func (e *Engine) precheck(ctx context.Context, a *actor, who auction.Actor, userID, clientCmdID string, expectSeq int64, cmd auction.Command, refs int) error {
	ids := make([]string, refs)
	for i := range ids {
		ids[i] = placeholderParticipant
	}
	probe := auction.BindParticipants(cmd, ids)
	var (
		derr error
		seq  int64
	)
	err := a.query(ctx, func(a *actor) {
		seq = a.state.Seq
		if _, hit := a.idem.get(userID, clientCmdID, e.now()); hit {
			return
		}
		if expectSeq != 0 && expectSeq != seq {
			derr = errStaleSeq
			return
		}
		a.refreshAI()
		_, derr = auction.DecideCommand(a.state, probe, auction.DecideContext{
			Now: e.now(), Actor: who, Entitlements: e.opts.Entitlements, Rules: a.rules,
			ActorParticipantID: placeholderParticipant, NewID: e.opts.NewID,
			Random: e.opts.Random, Wheel: a.wheel, Intake: a.intakeRules(),
		})
	})
	if err != nil {
		return err
	}
	if errors.Is(derr, errStaleSeq) {
		return &ConflictError{Seq: seq} // exactly the actor's answer to a stale expectSeq
	}
	if auction.CodeOf(derr) == auction.CodeConflict {
		return &ConflictError{Seq: seq, Err: derr} // with the seq, like the actor's answer
	}
	return derr
}

// errStaleSeq marks a precheck refused for its expectSeq.
var errStaleSeq = errors.New("engine: stale expectSeq")

// prepare resolves participants outside the actor (m1-design §4.3 step 5). who is the user
// as access resolved them.
func (e *Engine) prepare(ctx context.Context, a *actor, who auction.Actor, userID string, req dto.CommandRequest, cmd auction.Command) (*envelope, error) {
	env := &envelope{
		userID: userID, clientCmdID: req.ClientCmdID, expectSeq: req.ExpectSeq, typ: req.Type,
		actor: who, reply: make(chan reply, 1), names: map[string]string{},
	}
	if refs := auction.ParticipantRefs(cmd); len(refs) > 0 {
		ids := make([]string, len(refs))
		for i, ref := range refs {
			id, nick, err := e.st.upsertParticipant(ctx, e.opts.NewID(), a.streamerID, ref)
			if err != nil {
				return nil, err
			}
			ids[i] = id
			env.names[id] = nick
		}
		cmd = auction.BindParticipants(cmd, ids)
	}
	env.cmd = cmd
	if !auction.NeedsActorParticipant(cmd) {
		return env, nil // no manual bid by the user: no participant to resolve (review nit)
	}
	key := a.streamerID + "/" + userID
	if v, ok := e.selfParticipants.Load(key); ok && time.Since(v.(selfParticipant).at) < cacheTTL {
		// The name goes along every time: this actor (a new auction, a restart) may not
		// know the participant yet (QA BUG-01).
		self := v.(selfParticipant)
		env.actorParticipantID = self.id
		env.names[self.id] = self.nickname
		return env, nil
	}
	name, err := e.st.displayName(ctx, userID)
	if err != nil {
		return nil, err
	}
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		name = dto.Anonymous
	}
	if utf8.RuneCountInString(name) > auction.MaxNicknameLength {
		name = string([]rune(name)[:auction.MaxNicknameLength])
	}
	ref := auction.ParticipantRef{Source: auction.SourceManual, Key: auction.UserParticipantKey(userID), Nickname: name}
	id, nick, err := e.st.upsertParticipant(ctx, e.opts.NewID(), a.streamerID, ref)
	if err != nil {
		return nil, err
	}
	e.selfParticipants.Store(key, selfParticipant{id: id, nickname: nick, at: time.Now()})
	env.actorParticipantID = id
	env.names[id] = nick
	return env, nil
}

// reader is who reads a state (withState) and how to get the team they see it with: from
// the actor's grants when live, the engine's when ended. team runs only when called, in the
// goroutine that calls f.
type reader struct {
	who  auction.Actor
	team func(context.Context) []dto.TeamMember
}

// withState runs f on the auction's state: in its actor when live (retrying if the actor
// stops in between), on the final snapshot when ended. A user that allow refuses, or a
// moderator on an ended auction (PD-16), gets ErrForbidden before anything is read. f must
// not keep s. Live, the engine's cache only admits: the actor's grants decide (as for
// commands and subscriptions), reloaded first when stale (grantsStale). A user they do not
// know or allow refuses gets ErrForbidden; a failed reload is ErrUnavailable for everyone but
// the streamer, whom grants never decide.
func (e *Engine) withState(ctx context.Context, userID, auctionID string, allow func(auction.Actor) bool, f func(s *auction.Auction, v *view, r reader)) error {
	for range attempts {
		a, row, who, err := e.getRetry(ctx, auctionID, userID)
		if readRefused(who, err, allow) {
			err = ErrForbidden
		}
		if errors.Is(err, errEnded) {
			s, v, err := e.ended(ctx, row)
			if err != nil {
				return err
			}
			f(&s, v, reader{who: who, team: func(ctx context.Context) []dto.TeamMember {
				return e.team(ctx, row.StreamerID)
			}})
			return nil
		}
		if err != nil {
			return e.m.refused(forbiddenRead, err)
		}
		err = e.queryAs(ctx, a, userID, allow, func(a *actor, w auction.Actor) {
			r := reader{who: w, team: func(context.Context) []dto.TeamMember {
				return slices.Clone(a.lastTeam) // f runs in the actor; its result leaves it
			}}
			f(&a.state, a.view, r)
		})
		if !errors.Is(err, errActorGone) {
			return err
		}
	}
	return ErrUnavailable
}

// queryAs runs f in a's goroutine for userID as the actor's grants resolve them, when allow
// admits them (withState). The caller was admitted by the engine's cache; the actor's grants
// may be newer (a reload dropped the reader's subscription already) or older (a change is
// pending): they decide, after the pending change, as in subscribe. The streamer is admitted
// without grants, so a failed reload does not refuse their read. errActorGone: f never ran.
func (e *Engine) queryAs(ctx context.Context, a *actor, userID string, allow func(auction.Actor) bool, f func(a *actor, who auction.Actor)) error {
	refused, stale := false, false
	err := a.query(ctx, func(a *actor) {
		if a.grantsStale() && !a.reloadGrants() && userID != a.streamerID {
			stale = true
			return
		}
		w, ok := a.actorFor(userID)
		if !ok || !allow(w) {
			refused = true
			return
		}
		f(a, w)
	})
	switch {
	case err == nil && stale:
		return ErrUnavailable
	case err == nil && refused:
		return e.m.refused(forbiddenRead, ErrForbidden)
	}
	return err
}

// onLive runs f in the live auction's actor for userID when allow admits them, as withState
// does for a live auction. An ended auction is endedError for the streamer and ErrForbidden
// for anyone else (PD-16).
func (e *Engine) onLive(ctx context.Context, userID, auctionID string, allow func(auction.Actor) bool, f func(a *actor, who auction.Actor)) error {
	for range attempts {
		a, _, who, err := e.getRetry(ctx, auctionID, userID)
		if readRefused(who, err, allow) {
			err = ErrForbidden
		}
		if errors.Is(err, errEnded) {
			return endedError()
		}
		if err != nil {
			return e.m.refused(forbiddenRead, err)
		}
		if err := e.queryAs(ctx, a, userID, allow, f); !errors.Is(err, errActorGone) {
			return err
		}
	}
	return ErrUnavailable
}

// State returns the auction's privileged state: from the actor when live, from the final
// snapshot when ended. The streamer and their moderators (canRead), each in their audience.
func (e *Engine) State(ctx context.Context, userID, auctionID string) (dto.AuctionState, error) {
	var out dto.AuctionState
	err := e.withState(ctx, userID, auctionID, canRead, func(s *auction.Auction, v *view, r reader) {
		out = v.stateIn(s, audienceOf(r.who))
		out.Viewer = viewerOf(r.who)
		out.Team = r.team(ctx)
	})
	if err != nil {
		// A timed-out query may still run f later: out is not read (final review finding 2).
		return dto.AuctionState{}, err
	}
	return out, nil
}

// AdminState is State as the streamer for the admin area, which also reads the frozen live
// auction of a blocked streamer: no actor serves it, so its snapshot and the events after it
// are read instead.
func (e *Engine) AdminState(ctx context.Context, streamerID, auctionID string) (dto.AuctionState, error) {
	out, err := e.State(ctx, streamerID, auctionID)
	if !errors.Is(err, ErrBlocked) { // State checks whose auction it is before the block
		return out, err
	}
	s, _, err := e.st.latestSnapshot(ctx, auctionID)
	if err != nil {
		return dto.AuctionState{}, err
	}
	if err := e.st.eachEventPaged(ctx, auctionID, s.Seq, 0, func(se storedEvent) error { return s.ApplyInPlace(se.Event) }); err != nil {
		return dto.AuctionState{}, err
	}
	v, err := e.newView(ctx, &s, nil)
	if err != nil {
		return dto.AuctionState{}, err
	}
	return v.stateIn(&s, audienceOf(streamerActor(streamerID))), nil
}

// team is the team of streamerID's auctions by the engine's grants cache (teamOf), for an
// ended auction, which has no actor. A failed load does not fail the read: only the streamer
// reads an ended auction (PD-16), and they see a team of themselves alone, with a warning
// logged.
func (e *Engine) team(ctx context.Context, streamerID string) []dto.TeamMember {
	if e.opts.Grants == nil {
		return teamOf(streamerID, nil)
	}
	grants, err := e.grantsOf(ctx, streamerID)
	if err != nil {
		e.logger.Warn("engine: grants for an ended auction's team failed; the streamer alone", "streamer", streamerID, "err", err)
		return teamOf(streamerID, nil)
	}
	return teamOf(streamerID, grants)
}

// Table returns the auction's summary and lot table as a save (for POST /saves
// {fromAuctionId}). The streamer's only: saves are theirs.
func (e *Engine) Table(ctx context.Context, userID, auctionID string) (auction.Summary, []auction.SavedLot, error) {
	var (
		sum   auction.Summary
		table []auction.SavedLot
	)
	err := e.withState(ctx, userID, auctionID, isStreamer, func(s *auction.Auction, _ *view, _ reader) {
		sum, table = auction.SummaryOf(*s), auction.TableOf(*s)
	})
	if err != nil {
		return auction.Summary{}, nil, err // as State: f may still run after a timeout
	}
	return sum, table, nil
}

// Verify proves the "Done when" totals rule on the live state: invariants hold, every lot
// total equals its bid sum, a replay of the whole log equals the live state, and every
// rollback not undone reproduces when decided again from the log (m4-design §6.6). The log is
// streamed from the database, never held in memory at once. Who may: the streamer and
// moderators with View amounts (it replays the whole log, so it is not every reader's).
func (e *Engine) Verify(ctx context.Context, userID, auctionID string) (dto.VerifyResult, error) {
	var s auction.Auction
	if err := e.withState(ctx, userID, auctionID, canViewAmounts, func(st *auction.Auction, _ *view, _ reader) { s = st.Clone() }); err != nil {
		return dto.VerifyResult{}, err
	}
	out := dto.VerifyResult{Seq: s.Seq, Problems: []string{}}
	if err := auction.Check(s); err != nil {
		out.Problems = append(out.Problems, "invariants: "+err.Error())
	}
	for _, l := range s.Lots {
		if sum := l.Sum(); sum != l.Total {
			out.Problems = append(out.Problems, fmt.Sprintf("lot #%d %s: total %d != sum of bids %d", l.Number, l.ID, l.Total, sum))
		}
	}
	var (
		replay   auction.Auction
		replayed int
	)
	// Every rollback that is not undone is decided again from the log (m4-design §6.6).
	undone, _, err := e.st.undoneSince(ctx, auctionID, 0, s.Seq)
	if err != nil {
		return dto.VerifyResult{}, err
	}
	errStop := errors.New("stop")
	err = e.st.eachEventPaged(ctx, auctionID, 0, s.Seq, func(se storedEvent) error {
		var before auction.Auction
		check := se.Event.Type == auction.EventRolledBack && undone[se.Event.Seq] == 0
		if check {
			before = replay.Clone()
		}
		if err := replay.ApplyInPlace(se.Event); err != nil {
			out.Problems = append(out.Problems, fmt.Sprintf("replay stops at seq %d: %v", se.Event.Seq, err))
			return errStop
		}
		replayed++
		if check {
			problem, err := e.verifyRollback(ctx, auctionID, se.Event, &before, &replay)
			if err != nil {
				return err
			}
			if problem != "" {
				out.Problems = append(out.Problems, problem)
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, errStop) {
		return dto.VerifyResult{}, err
	}
	if replay.Seq != s.Seq {
		out.Problems = append(out.Problems, fmt.Sprintf("replay reached seq %d, live state is at %d", replay.Seq, s.Seq))
	} else if !sameState(replay, s) {
		out.Problems = append(out.Problems, fmt.Sprintf("a replay of %d events differs from the live state", replayed))
	}
	out.OK = len(out.Problems) == 0
	return out, nil
}

func sameState(a, b auction.Auction) bool {
	ja, err1 := json.Marshal(a)
	jb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(ja, jb)
}

// Subscribe implements realtime.Feed (m1-design §6.2). Who may: as State.
func (e *Engine) Subscribe(ctx context.Context, p realtime.Principal, auctionID string, afterSeq int64, s realtime.Subscriber) (func(), error) {
	for range attempts {
		a, row, who, err := e.getRetry(ctx, auctionID, p.UserID)
		if readRefused(who, err, canRead) {
			err = ErrForbidden
		}
		err = e.m.refused(forbiddenRead, err)
		switch {
		case errors.Is(err, errEnded):
			st, v, err := e.ended(ctx, row)
			if err != nil {
				return nil, err
			}
			state := v.stateIn(&st, audienceOf(who))
			state.Viewer, state.Team = viewerOf(who), e.team(ctx, row.StreamerID)
			s.Enqueue(snapshotFrame(auctionID, &state))
			return func() {}, nil
		case errors.Is(err, ErrNotFound):
			return nil, realtime.ErrNotFound
		case errors.Is(err, ErrForbidden), errors.Is(err, ErrBlocked):
			return nil, realtime.ErrForbidden
		case errors.Is(err, ErrBusy):
			return nil, realtime.ErrBusy
		case err != nil:
			return nil, err
		}
		sub := &subscription{s: s, userID: p.UserID} // the actor sets the audience (subscribe)
		var subErr error
		err = a.query(ctx, func(a *actor) { subErr = a.subscribe(sub, afterSeq) })
		if err == nil && subErr != nil {
			sub.cancelled.Store(true)
			return nil, ErrUnavailable
		}
		if err != nil {
			// The closure may still run later (a timed-out query stays queued): mark the
			// subscription dead so the actor skips it (review finding 2).
			sub.cancelled.Store(true)
			if errors.Is(err, errActorGone) {
				continue
			}
			return nil, err
		}
		return func() {
			if sub.cancelled.Swap(true) {
				return
			}
			select {
			case a.ctl <- func(a *actor) { delete(a.subs, sub) }:
			default: // the actor prunes cancelled subscriptions when it publishes or idles
			}
		}, nil
	}
	return nil, ErrUnavailable
}

// ended loads an ended auction's final state with names and messages.
func (e *Engine) ended(ctx context.Context, row auctionRow) (auction.Auction, *view, error) {
	s, ok, err := e.st.latestSnapshot(ctx, row.ID)
	if err != nil {
		return auction.Auction{}, nil, err
	}
	if !ok {
		return auction.Auction{}, nil, errNoSnapshot
	}
	v, err := e.newView(ctx, &s, nil)
	return s, v, err
}

// newView loads the names and messages of the bids in s and of extra (bids carried by the
// tail's events, which undo can restore).
func (e *Engine) newView(ctx context.Context, s *auction.Auction, extra []auction.Bid) (*view, error) {
	ids, keys := viewKeys(s, extra)
	names, staff, err := e.st.participants(ctx, onlyUUIDs(ids))
	if err != nil {
		return nil, err
	}
	texts, err := e.st.texts(ctx, onlyUUIDs(keys))
	if err != nil {
		return nil, err
	}
	return &view{names: names, staff: staff, texts: texts, limits: dto.Limits{
		MaxBids: e.opts.Entitlements.MaxBids, MaxLots: e.opts.Entitlements.MaxLots,
	}}, nil
}

func onlyUUIDs(ids []string) []string {
	out := ids[:0:0]
	for _, id := range ids {
		if uuidPattern.MatchString(id) {
			out = append(out, id)
		}
	}
	return out
}

// --- frames -----------------------------------------------------------------------------

func snapshotFrame(auctionID string, st *dto.AuctionState) []byte {
	b, err := json.Marshal(realtime.ServerMessage{Type: realtime.MsgSnapshot, AuctionID: auctionID, Seq: st.Seq, State: st})
	if err != nil {
		panic(err) // our own DTOs always marshal
	}
	return b
}

// eventsFrame builds an `events` message from already serialised LiveEvents, so each event
// is encoded once however many subscribers receive it. `events` is always present.
func eventsFrame(auctionID string, events []json.RawMessage) []byte {
	id, _ := json.Marshal(auctionID)
	n := 64 + len(id)
	for _, e := range events {
		n += len(e) + 1
	}
	b := make([]byte, 0, n)
	b = append(b, `{"type":"`+realtime.MsgEvents+`","auctionId":`...)
	b = append(b, id...)
	b = append(b, `,"events":[`...)
	for i, e := range events {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, e...)
	}
	return append(b, "]}"...)
}

func teamFrame(auctionID string, team []dto.TeamMember) []byte {
	b, err := json.Marshal(realtime.ServerMessage{Type: realtime.MsgTeam, AuctionID: auctionID, Team: team})
	if err != nil {
		panic(err) // our own DTOs always marshal
	}
	return b
}

func errorFrame(auctionID, code, message string) []byte {
	b, _ := json.Marshal(realtime.ServerMessage{Type: realtime.MsgError, AuctionID: auctionID, Code: code, Message: message})
	return b
}
