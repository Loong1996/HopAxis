package node

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// HTTP/2 can multiplex a long event reader and management pulls on a single
// transport. Canceling only a timed-out pull leaves the unusable socket in
// the pool, even though a newly dialed connection can recover immediately.
func TestCommunicationTimeoutReplacesHTTP2Socket(t *testing.T) {
	var requests atomic.Int32
	addresses := make(chan string, 2)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 {
			t.Error("not HTTP/2")
		}
		addresses <- r.RemoteAddr
		if requests.Add(1) == 1 {
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{}")
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	client := srv.Client()
	client.Timeout = 350 * time.Millisecond
	n := Node{client: client}
	n.o.Controller = srv.URL
	c := &n.communication
	oldCtx, cancel := context.WithCancel(context.Background())
	old := &streamSession{cancel: cancel, done: make(chan struct{}), changed: make(chan streamNotice, 1)}
	c.stream = old
	c.streamState = "sse"
	c.backoff = 3 * time.Second
	c.connected = time.Now()
	go func() { <-oldCtx.Done(); old.publish(streamNotice{serial: 99}); close(old.done) }()
	defer cancel()
	var reply spec.Reply
	if e := n.post(context.Background(), "exchange", spec.Report{}, &reply); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	if c.stream != nil || c.streamUpdates() != nil || c.streamState != "poll" || c.reason != "timeout" || !c.force || c.backoff != 6*time.Second {
		t.Fatal("timeout failed to retire reader or preserve exponential backoff")
	}
	select {
	case <-old.done:
	default:
		t.Fatal("reader was not joined")
	}
	delta := time.Until(c.retry)
	if delta < 2*time.Second || delta > 4500*time.Millisecond {
		t.Fatal("jitter outside expected interval", delta)
	}
	if e := n.post(context.Background(), "exchange", spec.Report{}, &reply); e != nil {
		t.Fatal(e)
	}
	if a, b := <-addresses, <-addresses; a == b {
		t.Fatal("reused unresponsive connection", a)
	}
	if c.receipt != nil {
		t.Fatal("retired session wake reached a new exchange")
	}
}

func TestCommunicationRetirementRequiresTransportTimeout(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	n := Node{client: &http.Client{}}
	link := &httptrace.GotConnInfo{Conn: a}
	ctx, stop := context.WithCancel(context.Background())
	stop()
	n.retireTimedOutLink(ctx, link, context.DeadlineExceeded)
	n.retireTimedOutLink(context.Background(), link, errors.New("application error"))
	n.retireTimedOutLink(context.Background(), nil, context.DeadlineExceeded)
	if e := a.SetDeadline(time.Now().Add(time.Second)); e != nil {
		t.Fatal("retired viable link")
	}
	n.retireTimedOutLink(context.Background(), link, context.DeadlineExceeded)
	if e := a.SetDeadline(time.Now().Add(time.Second)); e == nil {
		t.Fatal("failed to retire stalled link")
	}
}

func TestCommunicationReplacementPullOnceDuringBackoff(t *testing.T) {
	n := Node{}
	c := &n.communication
	c.streamState = "connecting"
	c.disconnected = time.Now().Add(-5 * time.Second)
	c.backoff = 8 * time.Second
	if !n.streamPullDue(streamNotice{ready: true}, 8*time.Second) || c.streamState != "sse" || !c.force || c.backoff != 8*time.Second {
		t.Fatal("recovered stream did not promptly resynchronize")
	}
	for i := uint64(1); i <= 15; i++ {
		if n.streamPullDue(streamNotice{serial: i, received: time.Now()}, 8*time.Second) {
			t.Fatal("ordinary event bypassed failed pull backoff")
		}
	}
	if !n.streamPullDue(streamNotice{serial: 16, received: time.Now()}, time.Second) {
		t.Fatal("healthy path failed to wake")
	}
}
