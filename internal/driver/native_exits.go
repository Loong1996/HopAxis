package driver

import (
	"context"
	"encoding/hex"
	"errors"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// A branch context lives until a hard stop or worker shutdown. Both TCP
// half-closes and UDP fast writes still use the underlying native socket.
type nativeConn struct {
	branch string
	net.Conn
	retire context.Context
}

// Count bytes on the supplier side independently of the customer meter.
// RX is traffic received by the supplier from the front. TCP probes used
// for opening the connection have no application payload.
type vendorConn struct {
	net.Conn
	meter *counter
}

func (c *vendorConn) Write(p []byte) (int, error) {
	n, e := c.Conn.Write(p)
	c.meter.rx.Add(uint64(n))
	return n, e
}
func (c *vendorConn) Read(p []byte) (int, error) {
	n, e := c.Conn.Read(p)
	c.meter.tx.Add(uint64(n))
	return n, e
}
func (c *vendorConn) CloseWrite() error {
	if x, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return x.CloseWrite()
	}
	return c.Conn.Close()
}

func (c *config) prepareNative() (*config, error) {
	owned := *c.Native
	owned.Branches = slices.Clone(owned.Branches)
	owned.Checks = maps.Clone(owned.Checks)
	c.Native = &owned
	r := c.Native
	bad := errors.New("invalid native exit assignment")
	check := func(id string) bool {
		if c.Protocol == "tcp" {
			return len(r.Checks) == 0
		}
		key := r.Checks[id]
		_, err := hex.DecodeString(key)
		return len(key) == 64 && err == nil
	}
	if !r.ValidOptions(c.Strategy) || r.ProbeSeconds > 0 && (c.Protocol == "udp" || c.SelfTargets != nil) {
		return nil, bad
	}
	if c.Role == "transit" {
		if len(r.Branches) != 0 || c.Strategy != "" || r.NoFailback || r.DialTimeoutMS != 0 || r.RetrySeconds != 0 ||
			len(c.hosts) == 0 || len(c.hosts) != len(c.Allow) || len(r.Checks) > 1 || !check(c.ID) {
			return nil, bad
		}
		target, err := c.target(c.Target)
		if err != nil {
			return nil, err
		}
		c.Target = target
		return c, nil
	}
	n := len(r.Branches)
	if c.Role != "entry" || c.SelfTargets != nil || c.Target != "" || n < 2 || n > 8 || len(r.Checks) > n ||
		!slices.Contains([]string{"failover", "round_robin", "latency", "random", "ip_hash"}, c.Strategy) {
		return nil, bad
	}
	ids := map[string]bool{c.ID: true}
	nodes := map[string]bool{c.NodeID: true}
	endpoints := map[string]bool{}
	for i, edge := range r.Branches {
		vendor := edge.Mapping != ""
		if vendor != strings.HasPrefix(edge.NodeID, "@") || edge.ExpiresAt < 0 || edge.ExpiresAt > 253402300799 ||
			vendor && (len(edge.NodeID) < 2 || strings.Contains(edge.NodeID, "/") || r.Checks[edge.ListenerID] != "") ||
			!vendor && (edge.ExpiresAt != 0 || !check(edge.ListenerID)) {
			return nil, bad
		}
		addr, err := c.target(edge.Endpoint)
		if err != nil || endpoints[addr] || edge.NodeID == "" || edge.ListenerID == "" || ids[edge.ListenerID] || nodes[edge.NodeID] ||
			len(edge.ListenerIDs)+len(edge.Via) > 0 {
			return nil, bad
		}
		ids[edge.ListenerID], nodes[edge.NodeID], endpoints[addr] = true, true, true
		edge.Endpoint = addr
		choice := c
		if i > 0 {
			clone := *c
			clone.additional = nil
			choice = &clone
			c.additional = append(c.additional, choice)
		}
		choice.nativeEdge = &edge
	}
	return c, nil
}

func (w *worker) nativeExcluded(id, network string) bool {
	d := w.exits.dispatch
	return d.snapshot()[id] || network == "tcp" && w.cfg.Native.ProbeSeconds > 0 && d.downstreamDown(id, time.Now())
}

func (w *worker) dialNative(ctx context.Context, d *net.Dialer, network string, source netip.Addr) (net.Conn, error) {
	s := w.exits
	order := s.order(network, time.Now(), source)
	last := errors.New("no eligible native exit")
	for pos, i := range order {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		edge := s.choices[i].nativeEdge
		id := edge.ListenerID
		if edge.ExpiresAt > 0 && time.Now().Unix() >= edge.ExpiresAt || w.nativeExcluded(id, network) {
			continue
		}
		timeout := time.Duration(w.cfg.Native.DialTimeoutMS) * time.Millisecond
		if timeout == 0 {
			timeout = 2 * time.Second
		}
		if end, ok := ctx.Deadline(); ok {
			timeout = min(timeout, time.Until(end)/time.Duration(len(order)-pos))
		}
		sub, cancel := context.WithTimeout(ctx, timeout)
		start := time.Now()
		conn, err := d.DialContext(sub, network, edge.Endpoint)
		// UDP connect cannot detect a dead relay. Challenge the authorized IX on
		// the actual socket. No client packet is sent until the nonce is returned.
		if err == nil && network == "udp" && edge.Mapping == "" {
			interrupt := context.AfterFunc(sub, func() { conn.Close() })
			err = checkDatagram(sub, conn, w.cfg.Native.Checks[id])
			if !interrupt() && err == nil {
				err = sub.Err()
			}
			if err == nil {
				err = conn.SetDeadline(time.Time{})
			}
		}
		cancel()
		if err != nil {
			if conn != nil {
				conn.Close()
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			s.record(network, i, 0, false, time.Now())
			last = err
			continue
		}
		flow := &s.nativeSessions[i]
		flow.mu.Lock()
		if edge.ExpiresAt > 0 && time.Now().Unix() >= edge.ExpiresAt || w.nativeExcluded(id, network) {
			flow.mu.Unlock()
			conn.Close()
			continue
		}
		if flow.parent == nil {
			if edge.ExpiresAt > 0 {
				flow.parent, flow.stop = context.WithDeadline(w.ctx, time.Unix(edge.ExpiresAt, 0))
			} else {
				flow.parent, flow.stop = context.WithCancel(w.ctx)
			}
		}
		if meter := s.choices[i].vendorMeter; meter != nil {
			conn = &vendorConn{conn, meter}
		}
		result := &nativeConn{Conn: conn, retire: flow.parent, branch: id}
		flow.mu.Unlock()
		s.recordPath(network, i, 0, time.Since(start), true, time.Now(), pos > 0)
		return result, nil
	}
	return nil, last
}

// The controller sends only listener IDs from the entry's own approved
// alternatives. A hard stop must never retire fixed or unrelated listeners.
func (m *Manager) StopNativeExits(ids []string) {
	if len(ids) == 0 {
		return
	}
	stopped := make(map[string]bool, len(ids))
	for _, id := range ids {
		stopped[id] = true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.running {
		if w.cfg.nativeEdge == nil {
			continue
		}
		for i, c := range w.exits.choices {
			if stopped[c.branchID()] && m.slots.dispatch.snapshot()[c.branchID()] {
				w.exits.nativeSessions[i].retire()
			}
		}
	}
}

type nativeProbeWindow struct {
	last                time.Time
	failures, successes int
	down                bool
}

func (s *nativeProbeWindow) update(now time.Time, interval time.Duration, ok bool, failures, successes int) bool {
	if s.last.IsZero() || now.Sub(s.last) >= interval*2 {
		*s = nativeProbeWindow{}
	}
	s.last = now
	if ok {
		s.failures = 0
		s.successes++
		if s.successes >= max(1, successes) {
			s.down = false
		}
	} else {
		s.successes = 0
		s.failures++
		if failures == 0 {
			failures = 2
		}
		if s.failures >= failures {
			s.down = true
		}
	}
	return s.down
}

// A TCP handshake with the IX says nothing about its own downstream dial.
// When explicitly enabled, check only the fixed target from that IX. Never
// send application bytes or assume a TCP result also describes UDP.
func (w *worker) observeNativeDestination() {
	interval := time.Duration(w.cfg.Native.ProbeSeconds) * time.Second
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var window nativeProbeWindow
	for {
		select {
		case <-w.ctx.Done():
			return
		case <-ticker.C:
		}
		select {
		case w.slots.targetChecks <- struct{}{}:
		default:
			continue
		}
		if !w.slots.targetRate.Allow() {
			<-w.slots.targetChecks
			continue
		}
		ctx, cancel := context.WithTimeout(w.ctx, 2*time.Second)
		conn, err := w.dialContext(ctx, "tcp", w.cfg.Target, netip.Addr{})
		cancel()
		if conn != nil {
			conn.Close()
		}
		<-w.slots.targetChecks
		now := time.Now()
		var until int64
		if window.update(now, interval, err == nil, w.cfg.Native.ProbeFailures, w.cfg.Native.ProbeSuccesses) {
			until = now.Add(interval * 2).Unix()
		}
		if (w.nativeDownUntil.Swap(until) > now.Unix()) != (until > 0) {
			select {
			case w.slots.changed <- struct{}{}:
			default:
			}
		}
	}
}
