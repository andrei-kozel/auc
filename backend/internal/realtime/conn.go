package realtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/time/rate"
)

// conn is one socket. The handler goroutine reads; writeLoop is the only writer of data
// frames. close may be called from any goroutine.
type conn struct {
	hub       *Hub
	ws        *websocket.Conn
	principal Principal
	ip        netip.Prefix // ipKey of the client address
	send      chan []byte
	// subs is auction id → subscription. The reader goroutine adds, replaces and cancels;
	// the feed's Ended (from an auction's actor) removes. Never held across a feed call or a
	// cancel.
	mu          sync.Mutex
	subs        map[string]*connSub
	ctx         context.Context
	cancel      context.CancelFunc
	limiter     *rate.Limiter // every client message
	subsLimiter *rate.Limiter // subscribe messages: each may build a snapshot (or read the DB)
	queued      atomic.Int64  // bytes in send
	closing     atomic.Bool   // set by the first close; later ones are no-ops
}

// connSub is one subscription of a socket and the Subscriber the feed sends it to. Each
// subscribe makes a new one, so an Ended for a subscription the client has since replaced
// (a resubscribe to the same auction) cannot remove the new one.
type connSub struct {
	c         *conn
	auctionID string
	cancel    func() // set before the entry is stored in c.subs
	ended     bool   // guarded by c.mu: Ended came, possibly before Subscribe returned
}

// Enqueue implements Subscriber.
func (s *connSub) Enqueue(msg []byte) { s.c.enqueue(msg) }

// Ended implements Subscriber: the feed sends nothing more, so the socket forgets the
// subscription (it no longer counts against MaxSubscriptions). Never blocks for long: it
// runs on the auction's actor.
func (s *connSub) Ended(string) {
	c := s.c
	c.mu.Lock()
	s.ended = true
	if c.subs[s.auctionID] == s {
		delete(c.subs, s.auctionID)
	}
	c.mu.Unlock()
}

// keep stores a subscription Subscribe has just returned, unless the feed ended it already;
// false means it was not stored.
func (c *conn) keep(s *connSub, cancel func()) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s.ended {
		return false
	}
	s.cancel = cancel
	c.subs[s.auctionID] = s
	return true
}

// drop removes auctionID's subscription and returns it (nil when there is none); the caller
// cancels it outside the lock.
func (c *conn) drop(auctionID string) *connSub {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.subs[auctionID]
	delete(c.subs, auctionID)
	return s
}

// dropAll removes every subscription and returns them to be cancelled.
func (c *conn) dropAll() []*connSub {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*connSub, 0, len(c.subs))
	for _, s := range c.subs {
		out = append(out, s)
	}
	clear(c.subs)
	return out
}

func (c *conn) subCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.subs)
}

// queueSlackBytes is what may already be queued when a message alone larger than the
// byte budget (a big snapshot) is accepted: a few small frames such as hello or an error
// must not turn a healthy socket into a "slow consumer" (M1 review L12).
const queueSlackBytes = 64 << 10

// enqueue queues a message without blocking. A queue that is full by count or by bytes
// means the client is too slow: close it with 4008 so it resubscribes instead of growing
// our memory. One message of any size is accepted into a queue holding at most
// queueSlackBytes, so memory stays within the budget plus slack plus one message.
func (c *conn) enqueue(msg []byte) {
	if c.ctx.Err() != nil || c.closing.Load() {
		return // closed: the subscription is being cancelled
	}
	n := int64(len(msg))
	budget := c.hub.opts.SendQueueBytes
	if total := c.queued.Add(n); total > budget && total-n > min(queueSlackBytes, budget/4) {
		c.queued.Add(-n)
		c.closeAsync(CloseResync, "slow consumer")
		return
	}
	select {
	case c.send <- msg:
	default:
		c.queued.Add(-n)
		c.closeAsync(CloseResync, "slow consumer")
	}
}

func (c *conn) writeLoop() {
	ping := time.NewTicker(c.hub.opts.PingInterval)
	defer ping.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case msg := <-c.send:
			c.queued.Add(-int64(len(msg)))
			ctx, cancel := context.WithTimeout(c.ctx, c.hub.opts.WriteTimeout)
			err := c.ws.Write(ctx, websocket.MessageText, msg)
			cancel()
			if err != nil {
				c.cancel()
				return
			}
		case <-ping.C:
			if c.sessionEnded() {
				c.closeAsync(CloseUnauthorized, "session ended")
				return
			}
			ctx, cancel := context.WithTimeout(c.ctx, c.hub.opts.WriteTimeout)
			err := c.ws.Ping(ctx)
			cancel()
			if err != nil {
				c.cancel()
				_ = c.ws.CloseNow()
				return
			}
		}
	}
}

func (c *conn) readLoop() {
	for {
		typ, data, err := c.ws.Read(c.ctx)
		if err != nil {
			return
		}
		if !c.limiter.Allow() {
			c.close(ClosePolicy, "too many messages")
			return
		}
		if typ != websocket.MessageText {
			c.close(ClosePolicy, "text frames only")
			return
		}
		var msg ClientMessage
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&msg); err != nil {
			c.close(ClosePolicy, "malformed message")
			return
		}
		if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) { // one JSON value per frame
			c.close(ClosePolicy, "malformed message")
			return
		}
		c.handle(msg)
	}
}

func (c *conn) handle(msg ClientMessage) {
	switch msg.Type {
	case MsgSubscribe:
		// Each subscribe may build a full snapshot or read the database, so it has its own
		// budget on top of the message rate; refused attempts count too.
		if !c.subsLimiter.Allow() {
			c.sendError(msg.AuctionID, ErrCodeRateLimited, "too many subscribes")
			return
		}
		if msg.AuctionID == "" || len(msg.AuctionID) > maxAuctionID {
			c.sendError("", ErrCodeBadRequest, "auctionId is required") // never echo an oversized id
			return
		}
		if msg.AfterSeq < 0 {
			c.sendError(msg.AuctionID, ErrCodeBadRequest, "afterSeq must not be negative")
			return
		}
		// A repeated subscribe replaces the old subscription (that is how a client resyncs).
		if old := c.drop(msg.AuctionID); old != nil {
			old.cancel()
		}
		if c.subCount() >= c.hub.opts.MaxSubscriptions {
			c.sendError(msg.AuctionID, ErrCodeRateLimited, "too many subscriptions")
			return
		}
		sub := &connSub{c: c, auctionID: msg.AuctionID}
		ctx, cancelCtx := context.WithTimeout(c.ctx, 5*time.Second)
		cancel, err := c.hub.feed.Subscribe(ctx, c.principal, msg.AuctionID, msg.AfterSeq, sub)
		cancelCtx()
		switch {
		case err == nil:
			if !c.keep(sub, cancel) {
				cancel() // ended while subscribing (refused by the actor); cancel is idempotent
			}
		case errors.Is(err, ErrNotFound):
			c.sendError(msg.AuctionID, ErrCodeAuctionNotFound, "no such auction")
		case errors.Is(err, ErrForbidden):
			c.sendError(msg.AuctionID, ErrCodeForbidden, "not allowed")
		case errors.Is(err, ErrBusy):
			c.sendError(msg.AuctionID, ErrCodeBusy, "try again")
		default:
			if c.ctx.Err() == nil {
				c.hub.logger.Warn("ws: subscribe", "err", err)
			}
			c.sendError(msg.AuctionID, ErrCodeUnavailable, "try again")
		}
	case MsgUnsubscribe:
		if s := c.drop(msg.AuctionID); s != nil {
			s.cancel()
		}
	case MsgPing:
		c.enqueue(pongMessage)
	default:
		// Not a close: a client newer than this server must keep its socket.
		c.sendError("", ErrCodeBadRequest, "unknown message type")
	}
}

var pongMessage = mustJSON(ServerMessage{Type: MsgPong})

// maxAuctionID bounds the auction ids a client may send (and get echoed back).
const maxAuctionID = 64

func (c *conn) sendError(auctionID, code, message string) {
	if len(auctionID) > maxAuctionID {
		auctionID = ""
	}
	c.enqueue(mustJSON(ServerMessage{Type: MsgError, AuctionID: auctionID, Code: code, Message: message}))
}

// close performs the close handshake, once per socket. It may block for the handshake;
// callers that must not block use closeAsync.
func (c *conn) close(code websocket.StatusCode, reason string) {
	if c.closing.CompareAndSwap(false, true) {
		c.doClose(code, reason)
	}
}

// closeAsync starts the close handshake in a goroutine. Only the first close of a socket
// spawns one, so a burst of events to a slow consumer cannot pile up goroutines.
func (c *conn) closeAsync(code websocket.StatusCode, reason string) {
	if c.closing.CompareAndSwap(false, true) {
		go c.doClose(code, reason)
	}
}

func (c *conn) doClose(code websocket.StatusCode, reason string) {
	_ = c.ws.Close(code, reason)
	c.cancel()
}

// sessionEnded re-checks the socket's session (Principal.Valid). Only ErrUnauthenticated
// ends it; a store that cannot answer keeps the socket open.
func (c *conn) sessionEnded() bool {
	if c.principal.Valid == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(c.ctx, 2*time.Second)
	defer cancel()
	err := c.principal.Valid(ctx)
	if err != nil && !errors.Is(err, ErrUnauthenticated) && c.ctx.Err() == nil {
		c.hub.logger.Warn("ws: re-check session", "err", err)
	}
	return errors.Is(err, ErrUnauthenticated)
}
