package node

import (
	"bufio"
	"context"
	"errors"
	"math/rand/v2"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type streamNotice struct {
	serial   uint64
	received time.Time
	ready    bool
	gap      bool
	reason   string
}
type streamSession struct {
	changed chan streamNotice
	cancel  context.CancelFunc
	done    chan struct{}
	client  *http.Client
	origin  string
}

func (s *streamSession) publish(v streamNotice) {
	select {
	case s.changed <- v:
	default:
		select {
		case <-s.changed:
		default:
		}
		v.gap = true
		s.changed <- v
	}
}
func (c *communication) streamUpdates() <-chan streamNotice {
	if c.stream == nil {
		return nil
	}
	return c.stream.changed
}
func (c *communication) stopStream() {
	if c.stream != nil {
		c.stream.cancel()
		<-c.stream.done
		c.stream = nil
	}
}
func (n *Node) ensureStream(ctx context.Context, now time.Time) {
	c := &n.communication
	keep := c.enabled() && !c.hint.Policy.PollOnly && n.auth.Pair.Cert != ""
	if c.stream != nil && (!keep || c.stream.client != n.client || c.stream.origin != n.managementOrigin()) {
		c.stopStream()
		c.retry = time.Time{}
	}
	if !keep {
		c.streamState = "poll"
		c.reason = "policy"
		return
	}
	if c.stream != nil || now.Before(c.retry) {
		return
	}
	streamCtx, cancel := context.WithCancel(ctx)
	session := &streamSession{changed: make(chan streamNotice, 1), cancel: cancel, done: make(chan struct{}), client: n.client, origin: n.managementOrigin()}
	c.stream = session
	c.streamState = "connecting"
	if c.tried {
		c.counter.add(func(v *spec.ManagementBytes) { v.Reconnects++ })
	}
	c.tried = true
	go session.read(streamCtx, &c.counter)
}
func (n *Node) streamNotice(v streamNotice) {
	c := &n.communication
	now := time.Now()
	if v.reason != "" {
		c.stopStream()
		c.streamState = "poll"
		c.reason = v.reason
		if c.disconnected.IsZero() {
			c.disconnected = now
		}
		if c.backoff == 0 || !c.connected.IsZero() && now.Sub(c.connected) > spec.StreamSilence {
			c.backoff = time.Second
		}
		c.retry = now.Add(c.backoff + time.Duration(rand.Int64N(int64(c.backoff/2))))
		c.backoff = min(30*time.Second, c.backoff*2)
		c.connected = time.Time{}
		c.force = true
	} else {
		if c.streamState != "sse" {
			c.connected = now
			if !c.disconnected.IsZero() {
				c.reconnectMS = now.Sub(c.disconnected).Milliseconds()
				c.disconnected = time.Time{}
			}
		}
		c.streamState = "sse"
		c.reason = ""
		if v.ready || v.gap {
			c.force = true
		}
		if v.serial > 0 {
			c.receipt = &spec.DeliveryReceipt{Event: v.serial, Notified: v.received.UnixMilli()}
		}
	}
	c.nextTraffic = time.Time{}
}

// An event reader owns one cancellable request. The normal client timeout
// still applies to every pull. A bounded header wait and frame watchdog
// detect buffering proxies even when their TCP connection remains open.
func (s *streamSession) read(parent context.Context, counter *managementCounter) {
	defer close(s.done)
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	guard := time.AfterFunc(10*time.Second, cancel)
	defer guard.Stop()
	fail := func(reason string) {
		if parent.Err() != nil {
			return
		}
		if ctx.Err() != nil {
			reason = "timeout"
		}
		s.publish(streamNotice{reason: reason})
	}
	req, err := http.NewRequestWithContext(ctx, "GET", s.origin+"/api/v2/node/events", nil)
	if err != nil {
		fail("origin")
		return
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Accept-Encoding", "identity")
	client := *s.client
	client.Timeout = 0
	counter.add(func(v *spec.ManagementBytes) { v.Requests++ })
	resp, err := client.Do(req)
	if err != nil {
		fail("connect")
		return
	}
	defer resp.Body.Close()
	kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode != http.StatusOK || kind != "text/event-stream" {
		fail("unsupported")
		return
	}
	err = readFrames(resp, counter, func(v streamNotice) {
		guard.Reset(spec.StreamSilence)
		if v.ready || v.serial > 0 {
			s.publish(v)
		}
	})
	if err != nil {
		fail("frame")
		return
	}
	fail("closed")
}

func readFrames(resp *http.Response, counter *managementCounter, emit func(streamNotice)) error {
	in := bufio.NewScanner(resp.Body)
	in.Buffer(make([]byte, 512), 4096)
	var previous, serial uint64
	var payload string
	var started, comment bool
	size := 0
	invalid := errors.New("invalid management event")
	for in.Scan() {
		line := in.Text()
		size += len(in.Bytes()) + 1
		if size > 4096 {
			return invalid
		}
		switch {
		case strings.HasPrefix(line, "id:"):
			id, err := strconv.ParseUint(strings.TrimSpace(strings.TrimPrefix(line, "id:")), 10, 64)
			if err != nil {
				return invalid
			}
			serial = id
		case strings.HasPrefix(line, "data:"):
			payload = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		case strings.HasPrefix(line, ":"):
			comment = true
		case line == "":
			counter.add(func(v *spec.ManagementBytes) {
				v.App.In += uint64(size)
				v.SSEBytes += uint64(size)
				if serial > 0 {
					v.Events++
				}
			})
			now := time.Now()
			switch {
			case !started && serial == 0 && payload == "ready":
				started = true
				emit(streamNotice{ready: true, received: now})
			case started && comment && serial == 0:
				emit(streamNotice{})
			case !started || serial == 0:
				return invalid
			case serial > previous:
				if _, err := strconv.ParseInt(payload, 10, 64); err != nil {
					return invalid
				}
				emit(streamNotice{serial: serial, received: now, gap: serial != previous+1})
				previous = serial
			}
			serial, payload, comment, size = 0, "", false, 0
		default:
			return invalid
		}
	}
	return in.Err()
}
