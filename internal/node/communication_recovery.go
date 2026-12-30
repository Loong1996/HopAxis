package node

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http/httptrace"
	"time"
)

// A timed-out HTTP/2 stream does not necessarily retire its socket. On a
// one-way path failure the shared TCP connection may remain established
// for minutes, leaving every new pull on the unreachable source interface.
// Retire exactly the socket that carried this pull. Identity, backoff, the
// assignment and the durable outbox are independent of its lifetime.
func (n *Node) retireTimedOutLink(ctx context.Context, link *httptrace.GotConnInfo, err error) {
	if err == nil || ctx.Err() != nil || link == nil || link.Conn == nil || !errors.Is(err, context.DeadlineExceeded) {
		return
	}
	conn := link.Conn
	// Avoid waiting for a TLS close notification on an unreachable network.
	if encrypted, ok := conn.(*tls.Conn); ok {
		conn = encrypted.NetConn()
	}
	_ = conn.Close()
	if n.communication.stream != nil {
		// Cancel and join the old reader, discarding any stale queued wake.
		// The normal stream clock supplies exponential backoff with jitter.
		n.streamNotice(streamNotice{reason: "timeout"})
	}
	n.client.CloseIdleConnections()
}

// A successfully authenticated replacement stream proves that the path
// recovered. Let its first event trigger one pull even during request
// backoff. Later ordinary events cannot bypass a failing pull's backoff.
func (n *Node) streamPullDue(event streamNotice, delay time.Duration) bool {
	c := &n.communication
	restored := event.reason == "" && (event.ready || event.serial > 0) && c.streamState == "connecting" && !c.disconnected.IsZero()
	n.streamNotice(event)
	return restored || delay == time.Second
}
