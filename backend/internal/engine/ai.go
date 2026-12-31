package engine

import (
	"context"
	"sync"
	"time"

	"auc/backend/internal/auction"
)

// aiTTL bounds how long an actor decides with the AI part of the intake rules it read, for
// changes made in another process (the server CLI's switch).
const aiTTL = 30 * time.Second

// aiLoadTimeout bounds one read in the actor goroutine.
const aiLoadTimeout = 2 * time.Second

// aiGens counts the changes of the AI rules, for one streamer or for everyone.
type aiGens struct {
	mu   sync.Mutex
	all  int64
	each map[string]int64
}

func (g *aiGens) of(streamerID string) int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.all + g.each[streamerID]
}

// AIChanged is called after a committed change of what Options.AIIntake answers for the
// streamer, or for everyone ("": an operator's switch). Live auctions read it again before
// their next decision. It never blocks.
func (e *Engine) AIChanged(streamerID string) {
	g := &e.ai
	g.mu.Lock()
	defer g.mu.Unlock()
	if streamerID == "" {
		g.all++
		return
	}
	if g.each == nil {
		g.each = map[string]int64{}
	}
	g.each[streamerID]++
}

// refreshAI re-reads the AI part of the intake rules when it changed or is old. If that
// fails, bids are still sent to a check as before, so none slips past the rules (the check
// itself looks at the settings again), but nothing is refunded: that setting may be off by now.
func (a *actor) refreshAI() {
	load := a.e.opts.AIIntake
	if load == nil {
		return
	}
	gen, now := a.e.ai.of(a.streamerID), a.e.opts.Now()
	if !a.aiLoadedAt.IsZero() && a.aiGen == gen && now.Sub(a.aiLoadedAt) < aiTTL {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), aiLoadTimeout)
	defer cancel()
	ai, err := load(ctx, a.streamerID)
	if err != nil {
		a.e.logger.Warn("engine: read AI settings", "auction", a.id, "err", err)
		a.ai.AutoRefund, a.aiLoadedAt = false, time.Time{}
		return
	}
	a.ai, a.aiGen, a.aiLoadedAt = ai, gen, now
}

// intakeRules are the rules paid bids are decided by.
func (a *actor) intakeRules() auction.IntakeRules {
	r := a.intake
	if a.e.opts.AIIntake != nil {
		r.AI = a.ai
	}
	return r
}
