package aicheck

import (
	"context"
	"errors"
	"slices"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/billing/plan"
	"auc/backend/internal/catalog"
	"auc/backend/internal/enrich"
)

// checkRow is one started check.
type checkRow struct {
	inboxID, auctionID, streamerID string
	run                            int64
	itemID                         string // a title a person chose
	createdAt                      time.Time
	auctionType                    string
	message                        string // "" also when it was erased
	again                          bool   // the bid was checked before: a person wants a new answer
}

// errAllowance: the plan's checks or the daily budget are used up.
var errAllowance = errors.New("aicheck: no checks left")

// running is one check while it runs. At most one check is taken from the allowance for it,
// and only when a provider is asked.
type running struct {
	*Service
	c        checkRow
	ent      plan.Entitlements
	period   period
	reserved bool
	answered bool // a provider answered or charged for a call
	guess    *auction.CheckGuess
}

// result runs the check. An error is temporary (the database): the job is tried again. Every
// other failure is a result.
func (s *Service) result(ctx context.Context, c checkRow) (found, error) {
	set, ent, on, err := s.allowed(ctx, c.streamerID)
	if err != nil {
		return found{}, err
	}
	if !on {
		return found{BidCheck: unavailable(auction.ReasonOff)}, nil
	}
	r := &running{Service: s, c: c, ent: ent, period: periodOf(ent, s.opts.Now())}
	res, err := r.run(ctx, set)
	if r.reserved && !r.answered {
		rctx, cancel := afterwards(ctx)
		defer cancel()
		if err := s.store.release(rctx, c.streamerID, r.period); err != nil {
			s.log.WarnContext(ctx, "aicheck: check not given back", "err", err)
		}
	}
	var provider *providerError
	why := auction.CheckReason("")
	switch {
	case err == nil:
		return found{res, r.guess}, nil
	case errors.Is(err, errAllowance):
		why = auction.ReasonAllowance
	case errors.Is(err, enrich.ErrRefused):
		why = auction.ReasonRefused
	case ctx.Err() != nil:
		why = auction.ReasonTimeout
	case errors.As(err, &provider):
		why = auction.ReasonProvider
		if errors.Is(err, context.DeadlineExceeded) {
			why = auction.ReasonTimeout
		}
	default:
		return found{}, err
	}
	return found{unavailable(why), r.guess}, nil
}

// found is a result for the auction. guess is the title of a message the catalogue does not
// have: made from the message, so it is kept apart from the check (rule A3).
type found struct {
	auction.BidCheck
	guess *auction.CheckGuess
}

func unavailable(why auction.CheckReason) auction.BidCheck {
	return auction.BidCheck{State: auction.CheckUnavailable, Reason: why}
}

// afterwards is a context for bookkeeping that must happen although the check's time is up.
func afterwards(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
}

// providerError marks an error of the model, as opposed to one of the database.
type providerError struct{ err error }

func (e *providerError) Error() string { return e.err.Error() }
func (e *providerError) Unwrap() error { return e.err }

// run finds the title and judges it (m6-design §3 steps 3–5).
func (r *running) run(ctx context.Context, set Settings) (auction.BidCheck, error) {
	items, sure, err := r.identify(ctx)
	if err != nil {
		return auction.BidCheck{}, err
	}
	titles := make([]auction.CheckItem, 0, len(items))
	for _, it := range items {
		if t, ok := checkItem(it); ok {
			titles = append(titles, t)
		} else if len(titles) == 0 {
			sure = false // the best match cannot be shown
		}
	}
	if len(titles) == 0 {
		return unavailable(auction.ReasonNotFound), nil
	}
	res := auction.BidCheck{State: auction.CheckDone, Route: auction.RouteReview}
	if len(titles) > 1 || !sure {
		res.Candidates = titles[:min(len(titles), auction.MaxCheckCandidates)]
	}
	if !sure {
		return res, nil // a person picks the title; judging a guess would only cost
	}
	item := items[0]
	res.Item = &titles[0]
	rules, err := r.store.Rules(ctx, r.c.streamerID, item.Kind)
	if err != nil {
		return auction.BidCheck{}, err
	}
	var judged enrich.Judged
	if len(rules.Rules) > 0 {
		verdicts, err := r.judge(ctx, rules, item)
		if err != nil {
			return auction.BidCheck{}, err
		}
		judged = enrich.Score(rules.Rules, verdicts)
		res.Score, res.RulesHash = judged.Score, rules.Hash
		res.Verdicts = make([]auction.CheckVerdict, len(judged.Verdicts))
		for i, v := range judged.Verdicts { // in rule order
			rule := rules.Rules[i]
			res.Verdicts[i] = auction.CheckVerdict{RuleID: rule.ID, Text: rule.Text, Hard: rule.Hard, Result: string(v.Result),
				Estimate: v.FactKey == "" && v.Result != enrich.ResultUnknown, Value: v.Value}
		}
	}
	sameType := string(item.Kind) == r.c.auctionType
	res.Route = auction.CheckRoute(enrich.Decide(judged, len(rules.Rules) > 0, sure, sameType, set.Thresholds))
	return res, nil
}

// checkItem is a catalogue title as the auction keeps it; false when it cannot (a name longer
// than a lot's).
func checkItem(it catalog.Item) (auction.CheckItem, bool) {
	title, err := auction.CleanText("title", it.Title(), auction.MaxLotNameLength)
	if err != nil {
		return auction.CheckItem{}, false
	}
	return auction.CheckItem{ID: it.ID, Title: title, Type: string(it.Kind), Year: it.Facts.Year, Links: it.Links(),
		Exclusive: it.Facts.Exclusive}, true
}

// identify returns the titles the message may mean, the best first, and whether the first one
// is surely meant.
func (r *running) identify(ctx context.Context) (items []catalog.Item, sure bool, err error) {
	if r.c.itemID != "" {
		items, err = r.opts.Titles.Get(ctx, []string{r.c.itemID})
		return items, len(items) > 0, err
	}
	for _, link := range enrich.StoreLinks(r.c.message) {
		item, ok, err := r.opts.Titles.ByLink(ctx, link)
		if err != nil {
			return nil, false, err
		}
		if ok {
			return []catalog.Item{item}, true, nil
		}
	}
	message := enrich.CleanMessage(r.c.message)
	if message == "" {
		return nil, false, nil
	}
	kind, hash := catalog.Kind(r.c.auctionType), messageHash(message)
	if !r.c.again {
		ids, sure, ok, err := r.store.identified(ctx, hash, kind)
		if err != nil {
			return nil, false, err
		}
		if ok {
			if items, err = r.opts.Titles.Get(ctx, ids); err != nil || len(items) == len(ids) {
				return items, sure, err
			}
			// A title left the catalogue: ask again.
		}
	}
	// A message that is nothing but the name of one title needs no model.
	if !r.c.again {
		named, err := r.opts.Titles.Lookup(ctx, catalog.Query{Names: []string{message}, Kind: kind})
		if err != nil {
			return nil, false, err
		}
		if len(named) == 1 {
			return named, true, nil
		}
	}
	var answer enrich.Identification
	if err := r.ask(ctx, func() (u enrich.Usage, err error) {
		answer, u, err = r.opts.Model.Identify(ctx, message, kind)
		return u, err
	}); err != nil {
		return nil, false, err
	}
	if items, sure, err = r.match(ctx, answer.Candidates); err != nil {
		return nil, false, err
	}
	// A title the catalogue does not have is not remembered: it may be added any time.
	if r.guess == nil && (len(items) > 0 || len(answer.Candidates) == 0) {
		ids := make([]string, len(items))
		for i, it := range items {
			ids[i] = it.ID
		}
		if err := r.store.saveIdentified(ctx, hash, kind, ids, sure); err != nil {
			return nil, false, err
		}
	}
	return items, sure, nil
}

// match finds the model's candidates in the catalogue: the best match of each, then further
// titles of the same name. The first is sure when the model is, the catalogue has it and the
// year does not contradict.
func (r *running) match(ctx context.Context, candidates []enrich.Candidate) (items []catalog.Item, sure bool, err error) {
	var more []catalog.Item
	for i, c := range candidates {
		q := catalog.Query{Names: []string{c.Title, c.OriginalTitle}, Kind: c.Kind, Year: c.Year}
		found, err := r.opts.Titles.Lookup(ctx, q)
		if err == nil && len(found) == 0 && c.Kind != "" {
			q.Kind = "" // a series the catalogue has as anime
			found, err = r.opts.Titles.Lookup(ctx, q)
		}
		if err != nil {
			return nil, false, err
		}
		if len(found) == 0 {
			if i == 0 && enrich.SureMatch(candidates) {
				if name, err := auction.CleanText("title", c.Title, auction.MaxLotNameLength); err == nil {
					r.guess = &auction.CheckGuess{Title: name, Type: string(c.Kind), Year: c.Year}
				}
			}
			continue
		}
		best := found[0]
		if i == 0 {
			gap := best.Facts.Year - c.Year
			sure = enrich.SureMatch(candidates) && (c.Year == 0 || best.Facts.Year == 0 || (gap >= -1 && gap <= 1))
		}
		items, more = append(items, best), append(more, found[1:]...)
	}
	seen := map[string]bool{}
	items = slices.DeleteFunc(append(items, more...), func(it catalog.Item) bool {
		dup := seen[it.ID]
		seen[it.ID] = true
		return dup
	})
	return items[:min(len(items), auction.MaxCheckCandidates)], sure, nil
}

// judge returns the verdicts of the rules about item.
func (r *running) judge(ctx context.Context, rules RuleSet, item catalog.Item) ([]enrich.Verdict, error) {
	verdicts, ok, err := r.store.verdicts(ctx, rules.Hash, item)
	if err != nil {
		return nil, err
	}
	// A person who checks again wants what was left open to be asked again.
	open := slices.ContainsFunc(verdicts, func(v enrich.Verdict) bool { return v.Result == enrich.ResultUnknown })
	if ok && !(r.c.again && open) {
		return verdicts, nil
	}
	if err := r.ask(ctx, func() (u enrich.Usage, err error) {
		verdicts, u, err = r.opts.Model.Judge(ctx, rules.Rules, item)
		return u, err
	}); err != nil {
		return nil, err
	}
	return verdicts, r.store.saveVerdicts(ctx, rules.Hash, item, verdicts)
}

// ask makes one model call within the allowance and books its cost.
func (r *running) ask(ctx context.Context, call func() (enrich.Usage, error)) error {
	if !r.reserved {
		ok, err := r.store.reserve(ctx, r.c.streamerID, r.period, r.ent.AIChecks, r.opts.DailyCapMicros)
		if err != nil {
			return err
		}
		if !ok {
			return errAllowance
		}
		r.reserved = true
	}
	u, err := call()
	r.answered = r.answered || err == nil || u.CostMicros > 0
	if u.CostMicros > 0 {
		bctx, cancel := afterwards(ctx)
		defer cancel()
		if berr := r.store.addSpend(bctx, r.c, r.period, u); berr != nil {
			// Not a reason to throw the paid answer away.
			r.log.ErrorContext(ctx, "aicheck: cost of a call not booked", "err", berr, "cost_micros", u.CostMicros)
		}
	}
	if err != nil {
		return &providerError{err}
	}
	return nil
}
