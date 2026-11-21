package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/obs"
	"auc/backend/internal/realtime"
	"auc/backend/internal/settings"
)

// Options tune the engine. Zero values get the defaults of m1-design §4.2.
type Options struct {
	InstanceID    string
	OwnerAddr     string        // internal address for Stage 2 forwarding; "" in M1
	LeaseTTL      time.Duration // 10 s
	RenewEvery    time.Duration // 3 s
	IdleAfter     time.Duration // 30 min
	IdleCheck     time.Duration // 1 min
	Mailbox       int           // 256
	Control       int           // 64
	MaxBatch      int           // 64
	SnapshotEvery int           // 200
	TailSize      int           // 1000
	IdemTTL       time.Duration // 10 min
	AcquireRetry  time.Duration // 3 s: how long a command waits for a lease held elsewhere
	Entitlements  auction.Entitlements
	// CheckInvariants runs auction.Check after every event (ENV=dev and tests); a violation
	// is logged at error level and stops the actor.
	CheckInvariants bool
	NewID           func() string
	Now             func() time.Time
}

func (o Options) withDefaults() Options {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	defInt := func(d *int, v int) {
		if *d <= 0 {
			*d = v
		}
	}
	if o.InstanceID == "" {
		o.InstanceID = "local"
	}
	def(&o.LeaseTTL, 10*time.Second)
	def(&o.RenewEvery, 3*time.Second)
	def(&o.IdleAfter, 30*time.Minute)
	def(&o.IdleCheck, time.Minute)
	def(&o.IdemTTL, 10*time.Minute)
	def(&o.AcquireRetry, 3*time.Second)
	defInt(&o.Mailbox, 256)
	defInt(&o.Control, 64)
	defInt(&o.MaxBatch, 64)
	defInt(&o.SnapshotEvery, 200)
	defInt(&o.TailSize, 1000)
	if o.Entitlements.MaxBids <= 0 {
		o.Entitlements.MaxBids = auction.DefaultMaxBids
	}
	if o.Entitlements.MaxLots <= 0 {
		o.Entitlements.MaxLots = auction.DefaultMaxLots
	}
	if o.NewID == nil {
		o.NewID = func() string { return uuid.Must(uuid.NewV7()).String() }
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return o
}

// Engine owns the actors of the live auctions on this instance (ADR-0003).
type Engine struct {
	st       *store
	settings *settings.Store
	logger   *slog.Logger
	m        *engineMetrics
	opts     Options

	mu      sync.Mutex
	actors  map[string]*actor
	loading map[string]*activation

	draining     atomic.Bool
	quit         chan struct{}
	quitOnce     sync.Once
	leaseHealthy atomic.Bool
	background   sync.WaitGroup // snapshot writers

	// selfParticipants caches each user's own manual participant: "streamerID/userID" → id.
	selfParticipants sync.Map
}

type activation struct {
	done chan struct{}
	a    *actor
	row  auctionRow
	err  error
}

// New creates an engine. metrics may be nil (tests); its collectors then go to a private
// registry.
func New(pool *pgxpool.Pool, logger *slog.Logger, metrics *obs.Metrics, opts Options) *Engine {
	e := &Engine{
		st: &store{pool: pool}, settings: settings.NewStore(pool), logger: logger,
		m: newEngineMetrics(metrics), opts: opts.withDefaults(),
		actors: map[string]*actor{}, loading: map[string]*activation{}, quit: make(chan struct{}),
	}
	e.leaseHealthy.Store(true)
	return e
}

// now is the engine clock in UTC with microsecond precision, as PostgreSQL stores it.
func (e *Engine) now() time.Time { return e.opts.Now().UTC().Truncate(time.Microsecond) }

// Start runs the batched lease renewal until ctx is done or Drain is called.
func (e *Engine) Start(ctx context.Context) {
	go e.renewLoop(ctx)
}

func (e *Engine) renewLoop(ctx context.Context) {
	t := time.NewTicker(e.opts.RenewEvery)
	defer t.Stop()
	lastOK := time.Now()
	unhealthyAfter := e.opts.LeaseTTL - min(3*time.Second, e.opts.LeaseTTL/3)
	for {
		select {
		case <-ctx.Done():
			return
		case <-e.quit:
			return
		case <-t.C:
		}
		actors := e.liveActors()
		if len(actors) == 0 {
			lastOK = time.Now()
			e.leaseHealthy.Store(true)
			continue
		}
		ids := make([]string, len(actors))
		for i, a := range actors {
			ids[i] = a.id
		}
		rctx, cancel := context.WithTimeout(ctx, e.opts.RenewEvery)
		held, err := e.st.renewLeases(rctx, e.opts.InstanceID, ids, e.opts.LeaseTTL)
		cancel()
		if err != nil {
			e.logger.Warn("engine: lease renewal failed", "err", err, "actors", len(ids))
			if time.Since(lastOK) > unhealthyAfter {
				e.leaseHealthy.Store(false)
			}
			continue
		}
		lastOK = time.Now()
		e.leaseHealthy.Store(true)
		for _, a := range actors {
			if epoch, ok := held[a.id]; !ok || epoch != a.epoch {
				e.m.leaseLost.Inc()
				e.logger.Warn("engine: lease lost", "auction", a.id, "epoch", a.epoch)
				a.requestStop(stopFenced)
			}
		}
	}
}

func (e *Engine) liveActors() []*actor {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]*actor, 0, len(e.actors))
	for _, a := range e.actors {
		out = append(out, a)
	}
	return out
}

// Drain stops activations, lets every actor finish its batch, write a snapshot and release
// its lease, and waits for them (ADR-0010 step 3, m1-design §4.8).
func (e *Engine) Drain(ctx context.Context) error {
	e.draining.Store(true)
	e.quitOnce.Do(func() { close(e.quit) })
	actors := e.liveActors()
	for _, a := range actors {
		a.requestStop(stopDrain)
	}
	for _, a := range actors {
		select {
		case <-a.done:
		case <-ctx.Done():
			return fmt.Errorf("engine: drain: %w", ctx.Err())
		}
	}
	done := make(chan struct{})
	go func() { e.background.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("engine: drain: %w", ctx.Err())
	}
}

// --- registry ---------------------------------------------------------------------------

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// get returns the auction's actor, activating it if needed. An ended auction returns
// errEnded with its row; a lease held elsewhere returns errNotOwner.
func (e *Engine) get(ctx context.Context, id string) (*actor, auctionRow, error) {
	if !uuidPattern.MatchString(id) {
		return nil, auctionRow{}, ErrNotFound
	}
	for {
		if e.draining.Load() {
			return nil, auctionRow{}, ErrUnavailable
		}
		e.mu.Lock()
		if a := e.actors[id]; a != nil {
			e.mu.Unlock()
			return a, auctionRow{ID: id, StreamerID: a.streamerID, Status: auction.StatusLive}, nil
		}
		if l := e.loading[id]; l != nil {
			e.mu.Unlock()
			select {
			case <-l.done:
				if l.err == nil && l.a.stopping() {
					continue // it already stopped again; activate anew
				}
				return l.a, l.row, l.err
			case <-ctx.Done():
				return nil, auctionRow{}, ctx.Err()
			}
		}
		l := &activation{done: make(chan struct{})}
		e.loading[id] = l
		e.mu.Unlock()

		// Loading is shared by every waiter, so it must not die with the first request.
		lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		l.a, l.row, l.err = e.activate(lctx, id)
		cancel()

		e.mu.Lock()
		delete(e.loading, id)
		if l.err == nil {
			if e.draining.Load() {
				l.err = ErrUnavailable
			} else {
				e.actors[id] = l.a
				e.m.actorsLive.Inc()
				go l.a.run()
			}
		}
		e.mu.Unlock()
		if l.err != nil && l.a != nil {
			l.a.releaseLease() // loaded during a drain: let the next owner have it
			l.a = nil
		}
		close(l.done)
		return l.a, l.row, l.err
	}
}

// getRetry is get with the M1 blue/green rule: a lease held elsewhere is retried every
// 250 ms for up to AcquireRetry, then ErrUnavailable (m1-design §4.3 step 3).
func (e *Engine) getRetry(ctx context.Context, id string) (*actor, auctionRow, error) {
	deadline := time.Now().Add(e.opts.AcquireRetry)
	for {
		a, row, err := e.get(ctx, id)
		if !errors.Is(err, errNotOwner) {
			return a, row, err
		}
		if time.Now().After(deadline) {
			return nil, row, ErrUnavailable
		}
		select {
		case <-time.After(250 * time.Millisecond):
		case <-ctx.Done():
			return nil, row, ctx.Err()
		}
	}
}

func (e *Engine) forget(a *actor) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.actors[a.id] == a {
		delete(e.actors, a.id)
		e.m.actorsLive.Dec()
	}
}

// --- public API ---------------------------------------------------------------------------

var clientCmdIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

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
		Rules: settings.TimerRules(sett), NewID: e.opts.NewID,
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

func decodeCursor(s string) (cursor, error) {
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
	for attempt := 0; ; attempt++ {
		if e.draining.Load() {
			return dto.CommandResult{}, ErrUnavailable
		}
		a, row, err := e.getRetry(ctx, auctionID)
		if errors.Is(err, errEnded) {
			if row.StreamerID != userID {
				return dto.CommandResult{}, ErrForbidden
			}
			return dto.CommandResult{}, endedError()
		}
		if err != nil {
			return dto.CommandResult{}, err
		}
		if a.streamerID != userID {
			return dto.CommandResult{}, ErrForbidden
		}
		env, err := e.prepare(ctx, a, userID, req, cmd)
		if err != nil {
			return dto.CommandResult{}, err
		}
		select {
		case a.mailbox <- env:
		case <-a.done:
			continue // stopped between lookup and send: activate again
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
			if attempt >= 2 {
				return dto.CommandResult{}, ErrUnavailable
			}
			// Not processed (every processed envelope is replied before the actor stops).
		}
	}
}

// prepare resolves participants outside the actor (m1-design §4.3 step 5).
func (e *Engine) prepare(ctx context.Context, a *actor, userID string, req dto.CommandRequest, cmd auction.Command) (*envelope, error) {
	env := &envelope{
		userID: userID, clientCmdID: req.ClientCmdID, expectSeq: req.ExpectSeq,
		actor: streamerActor(userID), reply: make(chan reply, 1), names: map[string]string{},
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
	key := a.streamerID + "/" + userID
	if v, ok := e.selfParticipants.Load(key); ok {
		env.actorParticipantID = v.(string)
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
	e.selfParticipants.Store(key, id)
	env.actorParticipantID = id
	env.names[id] = nick
	return env, nil
}

// State returns the auction's privileged state: from the actor when live, from the final
// snapshot when ended.
func (e *Engine) State(ctx context.Context, userID, auctionID string) (dto.AuctionState, error) {
	a, row, err := e.getRetry(ctx, auctionID)
	if errors.Is(err, errEnded) {
		if row.StreamerID != userID {
			return dto.AuctionState{}, ErrForbidden
		}
		s, v, err := e.ended(ctx, row)
		if err != nil {
			return dto.AuctionState{}, err
		}
		return v.state(&s), nil
	}
	if err != nil {
		return dto.AuctionState{}, err
	}
	if a.streamerID != userID {
		return dto.AuctionState{}, ErrForbidden
	}
	var out dto.AuctionState
	err = a.query(ctx, func(a *actor) { out = a.view.state(&a.state) })
	return out, err
}

// Table returns the auction's lot table as a save (for POST /saves {fromAuctionId}).
func (e *Engine) Table(ctx context.Context, userID, auctionID string) (auction.Summary, []auction.SavedLot, error) {
	a, row, err := e.getRetry(ctx, auctionID)
	if errors.Is(err, errEnded) {
		if row.StreamerID != userID {
			return auction.Summary{}, nil, ErrForbidden
		}
		s, _, err := e.ended(ctx, row)
		if err != nil {
			return auction.Summary{}, nil, err
		}
		return auction.SummaryOf(s), auction.TableOf(s), nil
	}
	if err != nil {
		return auction.Summary{}, nil, err
	}
	if a.streamerID != userID {
		return auction.Summary{}, nil, ErrForbidden
	}
	var (
		sum   auction.Summary
		table []auction.SavedLot
	)
	err = a.query(ctx, func(a *actor) { sum, table = auction.SummaryOf(a.state), auction.TableOf(a.state) })
	return sum, table, err
}

// Verify proves the "Done when" totals rule on the live state: invariants hold, every lot
// total equals its bid sum, and a replay of the whole log equals the live state.
func (e *Engine) Verify(ctx context.Context, userID, auctionID string) (dto.VerifyResult, error) {
	var s auction.Auction
	a, row, err := e.getRetry(ctx, auctionID)
	switch {
	case errors.Is(err, errEnded):
		if row.StreamerID != userID {
			return dto.VerifyResult{}, ErrForbidden
		}
		if s, _, err = e.ended(ctx, row); err != nil {
			return dto.VerifyResult{}, err
		}
	case err != nil:
		return dto.VerifyResult{}, err
	default:
		if a.streamerID != userID {
			return dto.VerifyResult{}, ErrForbidden
		}
		if err := a.query(ctx, func(a *actor) { s = a.state.Clone() }); err != nil {
			return dto.VerifyResult{}, err
		}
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
	events, err := e.st.events(ctx, auctionID, 0, s.Seq)
	if err != nil {
		return dto.VerifyResult{}, err
	}
	var replay auction.Auction
	for _, se := range events {
		if err := replay.ApplyInPlace(se.Event); err != nil {
			out.Problems = append(out.Problems, fmt.Sprintf("replay stops at seq %d: %v", se.Event.Seq, err))
			break
		}
	}
	if replay.Seq != s.Seq {
		out.Problems = append(out.Problems, fmt.Sprintf("replay reached seq %d, live state is at %d", replay.Seq, s.Seq))
	} else if !sameState(replay, s) {
		out.Problems = append(out.Problems, fmt.Sprintf("a replay of %d events differs from the live state", len(events)))
	}
	out.OK = len(out.Problems) == 0
	return out, nil
}

func sameState(a, b auction.Auction) bool {
	ja, err1 := json.Marshal(a)
	jb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(ja, jb)
}

// SettingsChanged hands new timer rules to the streamer's live actor, if loaded.
func (e *Engine) SettingsChanged(streamerID string, rules auction.TimerRules) {
	for _, a := range e.liveActors() {
		if a.streamerID != streamerID {
			continue
		}
		select {
		case a.ctl <- func(a *actor) { a.rules = rules }:
		case <-a.done:
		case <-time.After(time.Second):
			e.logger.Warn("engine: settings change not delivered", "auction", a.id)
		}
	}
}

// Subscribe implements realtime.Feed (m1-design §6.2).
func (e *Engine) Subscribe(ctx context.Context, p realtime.Principal, auctionID string, afterSeq int64, s realtime.Subscriber) (func(), error) {
	a, row, err := e.getRetry(ctx, auctionID)
	switch {
	case errors.Is(err, errEnded):
		if row.StreamerID != p.UserID {
			return nil, realtime.ErrForbidden
		}
		st, v, err := e.ended(ctx, row)
		if err != nil {
			return nil, err
		}
		state := v.state(&st)
		s.Enqueue(snapshotFrame(auctionID, &state))
		return func() {}, nil
	case errors.Is(err, ErrNotFound):
		return nil, realtime.ErrNotFound
	case errors.Is(err, ErrBusy):
		return nil, realtime.ErrBusy
	case err != nil:
		return nil, err
	}
	if a.streamerID != p.UserID {
		return nil, realtime.ErrForbidden
	}
	sub := &subscription{s: s}
	if err := a.query(ctx, func(a *actor) { a.subscribe(sub, afterSeq) }); err != nil {
		return nil, err
	}
	return func() {
		if sub.cancelled.Swap(true) {
			return
		}
		select {
		case a.ctl <- func(a *actor) { delete(a.subs, sub) }:
		default: // the actor drops cancelled subscriptions when it next publishes
		}
	}, nil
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
	v, err := e.newView(ctx, &s)
	return s, v, err
}

func (e *Engine) newView(ctx context.Context, s *auction.Auction) (*view, error) {
	names, err := e.st.names(ctx, onlyUUIDs(participantIDs(s)))
	if err != nil {
		return nil, err
	}
	texts, err := e.st.texts(ctx, onlyUUIDs(textKeys(s)))
	if err != nil {
		return nil, err
	}
	return &view{names: names, texts: texts, limits: dto.Limits{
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

func errorFrame(auctionID, code, message string) []byte {
	b, _ := json.Marshal(realtime.ServerMessage{Type: realtime.MsgError, AuctionID: auctionID, Code: code, Message: message})
	return b
}
