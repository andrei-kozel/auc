package realtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"sync"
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
	ip        netip.Addr
	send      chan []byte
	subs      map[string]struct{} // guarded by hub.mu
	ctx       context.Context
	cancel    context.CancelFunc
	limiter   *rate.Limiter
	closeOnce sync.Once
}

// enqueue queues a message without blocking. A full queue means the client is too slow:
// close it with 4008 so it reloads its snapshot instead of growing our memory.
func (c *conn) enqueue(msg []byte) {
	select {
	case c.send <- msg:
	default:
		go c.close(CloseResync, "slow consumer")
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
		c.handle(msg)
	}
}

func (c *conn) handle(msg ClientMessage) {
	switch msg.Type {
	case MsgSubscribe:
		if msg.AuctionID == "" || len(msg.AuctionID) > 64 {
			c.sendError(msg.AuctionID, "bad_request", "auctionId is required")
			return
		}
		ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
		err := c.hub.authz(ctx, c.principal, msg.AuctionID)
		cancel()
		switch {
		case errors.Is(err, ErrNotFound):
			c.sendError(msg.AuctionID, "not_found", "no such auction")
			return
		case errors.Is(err, ErrForbidden):
			c.sendError(msg.AuctionID, "forbidden", "not allowed")
			return
		case err != nil:
			c.hub.logger.Warn("ws: authorize subscription", "err", err)
			c.sendError(msg.AuctionID, "unavailable", "try again")
			return
		}
		if err := c.hub.subscribe(c, msg.AuctionID); err != nil {
			c.sendError(msg.AuctionID, "rate_limited", "too many subscriptions")
			return
		}
		c.enqueue(mustJSON(ServerMessage{Type: MsgSubscribed, AuctionID: msg.AuctionID}))
	case MsgUnsubscribe:
		c.hub.unsubscribe(c, msg.AuctionID)
	default:
		c.sendError("", "bad_request", "unknown message type")
	}
}

func (c *conn) sendError(auctionID, code, message string) {
	c.enqueue(mustJSON(ServerMessage{Type: MsgError, AuctionID: auctionID, Code: code, Message: message}))
}

// close performs the close handshake once. It may block for the handshake, so callers that
// must not block run it in a goroutine.
func (c *conn) close(code websocket.StatusCode, reason string) {
	c.closeOnce.Do(func() {
		_ = c.ws.Close(code, reason)
		c.cancel()
	})
}
