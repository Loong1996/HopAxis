package driver

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

type carrierDialer interface {
	DialContext(context.Context, string, string) (net.Conn, error)
}

type routeProcess struct {
	cfg     *config
	child   atomic.Pointer[child]
	test    routeTest
	tcpTest routeTest
}

type routeTest struct {
	mu       sync.Mutex
	udp      net.Conn
	last     time.Time
	duration time.Duration
	err      error
}

func (c *config) routedChild() bool {
	return c.Role == "entry" && (c.Stream != nil || c.FXP != nil && c.FXP.Routed)
}
func (c *config) branchID() string {
	if c.nativeEdge != nil {
		return c.nativeEdge.ListenerID
	}
	if c.Stream != nil {
		return c.streamEdge.ListenerID
	}
	if c.FXP != nil {
		return c.FXP.LinkID
	}
	if c.Tunnel != nil {
		return c.Tunnel.RelayID
	}
	return ""
}
func (w *worker) prepareBranches(ctx context.Context) error {
	for _, choice := range w.exits.choices {
		child, e := launch(ctx, choice, w.slots)
		if e != nil {
			return e
		}
		p := &routeProcess{cfg: choice}
		p.child.Store(child)
		w.paths = append(w.paths, p)
	}
	return nil
}

// A failed local child is restarted independently of the other choices.
// Existing sessions on a healthy path are not torn down.
func (w *worker) watchBranch(p *routeProcess) {
	for {
		c := p.child.Load()
		select {
		case <-w.ctx.Done():
			return
		case <-c.done:
		}
		for {
			select {
			case <-w.ctx.Done():
				return
			case <-time.After(time.Second):
			}
			n, e := launch(w.ctx, p.cfg, w.slots)
			if e != nil {
				continue
			}
			p.child.Store(n)
			break
		}
	}
}
func (w *worker) closeBranches() {
	for _, p := range w.paths {
		if worker := p.child.Load(); worker != nil && worker.alive() {
			worker.stop()
		}
		p.test.mu.Lock()
		if p.test.udp != nil {
			p.test.udp.Close()
		}
		p.test.mu.Unlock()
	}
}

// A one-round-trip nonce reaches the authorized remote listener over exactly
// the same fixed UDP path as the FXP frames. It never enters the target or
// sends customer bytes. The reply authenticates path readiness, not delivery.
var routePrefix = []byte("HAX-CHECK\x01")

func routeMAC(key string, body []byte) []byte {
	h := hmac.New(sha256.New, []byte(key))
	h.Write(body)
	return h.Sum(nil)
}
func (w *worker) answerRoute(peer netip.AddrPort, b []byte) bool {
	if len(b) != len(routePrefix)+1+16+sha256.Size || !bytes.HasPrefix(b, routePrefix) || w.cfg.Role != "transit" {
		return false
	}
	var key string
	if v := w.cfg.FXP; v != nil && v.Routed {
		key = v.Key
	}
	if v := w.cfg.Stream; v != nil {
		key = v.Material.Checks[w.cfg.ID]
	}
	if v := w.cfg.Native; v != nil {
		key = v.Checks[w.cfg.ID]
	}
	if key == "" {
		return false
	}
	body := b[:len(b)-sha256.Size]
	if body[len(routePrefix)] != 0 || !hmac.Equal(routeMAC(key, body), b[len(body):]) {
		return false
	}
	if w.cfg.Native == nil && (w.child == nil || !w.child.alive()) {
		return true
	}
	body[len(routePrefix)] = 1
	copy(b[len(body):], routeMAC(key, body))
	_, _ = w.udp.WriteToUDPAddrPort(b, peer)
	return true
}
func (t *routeTest) check(ctx context.Context, d carrierDialer, endpoint, key string) (time.Duration, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if time.Since(t.last) < 250*time.Millisecond {
		return t.duration, t.err
	}
	start := time.Now()
	err := t.once(ctx, d, endpoint, key)
	t.last = time.Now()
	t.duration = t.last.Sub(start)
	t.err = err
	if err != nil && t.udp != nil {
		_ = t.udp.Close()
		t.udp = nil
	}
	return t.duration, err
}
func (t *routeTest) once(ctx context.Context, d carrierDialer, endpoint, key string) error {
	if t.udp == nil {
		c, e := d.DialContext(ctx, "udp", endpoint)
		if e != nil {
			return e
		}
		t.udp = c
	}
	return checkDatagram(ctx, t.udp, key)
}

func checkDatagram(ctx context.Context, conn net.Conn, key string) error {
	until, ok := ctx.Deadline()
	if !ok {
		until = time.Now().Add(time.Second)
	}
	if err := conn.SetDeadline(until); err != nil {
		return err
	}
	challenge := append([]byte{}, routePrefix...)
	challenge = append(challenge, 0)
	challenge = append(challenge, make([]byte, 16)...)
	rand.Read(challenge[len(routePrefix)+1:])
	packet := append(challenge, routeMAC(key, challenge)...)
	if _, e := conn.Write(packet); e != nil {
		return e
	}
	var answer [80]byte
	n, e := conn.Read(answer[:])
	if e != nil {
		return e
	}
	challenge[len(routePrefix)] = 1
	if n != len(packet) || !bytes.Equal(answer[:len(challenge)], challenge) || !hmac.Equal(answer[len(challenge):n], routeMAC(key, challenge)) {
		return errors.New("carrier acknowledgement rejected")
	}
	return nil
}
func (p *routeProcess) ready(ctx context.Context, d *net.Dialer, network string) (time.Duration, error) {
	if p.cfg.Stream != nil {
		return p.streamReady(ctx, d, network)
	}
	var dial carrierDialer = d
	if p.cfg.wire != nil {
		dial = p.cfg.wire
	}
	if network == "tcp" && p.cfg.Driver != "fxp-v2udp" {
		return p.tcpTest.checkFXP(ctx, dial, p.cfg.FXP)
	}
	return p.test.check(ctx, dial, p.cfg.FXP.Endpoint, p.cfg.FXP.Key)
}
func (w *worker) dialPath(ctx context.Context, network string, source netip.Addr) (net.Conn, error) {
	d := &net.Dialer{Timeout: dialTimeout}
	order := w.exits.order(network, time.Now(), source)
	for pos, i := range order {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		p := w.paths[i]
		c := p.child.Load()
		if c == nil || !c.alive() {
			w.exits.record(network, i, 0, false, time.Now())
			continue
		}
		sub, stop := context.WithTimeout(ctx, time.Second)
		cost, e := p.ready(sub, d, network)
		stop()
		if e != nil || !c.alive() {
			w.exits.record(network, i, 0, false, time.Now())
			continue
		}
		if len(w.paths) > 1 && w.slots.dispatch.snapshot()[p.cfg.branchID()] {
			continue
		}
		conn, err := d.DialContext(ctx, network, c.address)
		w.exits.recordPath(network, i, 0, cost, err == nil, time.Now(), pos > 0)
		if err == nil {
			return conn, nil
		}
	}
	return nil, errors.New("no authorized carrier is currently available")
}
