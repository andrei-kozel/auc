package realtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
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
	subs      map[string]func() // auction id → cancel; used only by the reader goroutine
	ctx       context.Context
	cancel    context.CancelFunc
	limiter   *rate.Limiter
	closing   atomic.Bool // set by the first close; later ones are no-ops
}

// Enqueue implements Subscriber.
func (c *conn) Enqueue(msg []byte) { c.enqueue(msg) }

// enqueue queues a message without blocking. A full queue means the client is too slow:
// close it with 4008 so it resubscribes instead of growing our memory.
func (c *conn) enqueue(msg []byte) {
	if c.ctx.Err() != nil {
		return // closed: the subscription is being cancelled
	}
	select {
	case c.send <- msg:
	default:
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
			ctx, cancel := context.WithTimeout(c.ctx, c.hub.opts.WriteTimeout)
			err := c.ws.Write(ctx, websocket.MessageText, msg)
			cancel()
			if err != nil {
				c.cancel()
				return
			}
		case <-ping.C:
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
		if msg.AuctionID == "" || len(msg.AuctionID) > maxAuctionID || msg.AfterSeq < 0 {
			c.sendError("", ErrCodeBadRequest, "auctionId is required") // never echo an oversized id
			return
		}
		// A repeated subscribe replaces the old subscription (that is how a client resyncs).
		if cancel, ok := c.subs[msg.AuctionID]; ok {
			cancel()
			delete(c.subs, msg.AuctionID)
		}
		if len(c.subs) >= c.hub.opts.MaxSubscriptions {
			c.sendError(msg.AuctionID, ErrCodeRateLimited, "too many subscriptions")
			return
		}
		ctx, cancelCtx := context.WithTimeout(c.ctx, 5*time.Second)
		cancel, err := c.hub.feed.Subscribe(ctx, c.principal, msg.AuctionID, msg.AfterSeq, c)
		cancelCtx()
		switch {
		case err == nil:
			c.subs[msg.AuctionID] = cancel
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
		if cancel, ok := c.subs[msg.AuctionID]; ok {
			cancel()
			delete(c.subs, msg.AuctionID)
		}
	default:
		c.sendError("", ErrCodeBadRequest, "unknown message type")
	}
}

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
