package driver

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// An external forwarder acknowledges the loopback connection before it
// connects upstream. Only native dialing and the built-in Relay CONNECT
// response let us fail over before sending any client bytes.
func (c *config) prepareTargets() error {
	if c.Targets == nil {
		return nil
	}
	direct := c.Driver == "native" && c.Tunnel == nil && c.WireGuard == ""
	relay := c.Driver == "gost" && c.Tunnel != nil && !c.exit() && c.Strategy != "reverse"
	if c.Role != "entry" || (!direct && !relay) {
		return errors.New("target pool requires a direct native entry or a forward GOST tunnel")
	}
	p := *c.Targets
	if e := p.CheckProbes(c.Protocol, c.Driver, c.SelfTargets != nil); e != nil {
		return e
	}
	switch p.Strategy {
	case "failover", "round_robin", "random", "ip_hash":
	default:
		return errors.New("unknown target strategy")
	}
	if len(p.Addresses) < 2 || len(p.Addresses) > 11 {
		return errors.New("target pool requires 2 to 11 addresses")
	}
	p.Addresses = slices.Clone(p.Addresses)
	for i, raw := range p.Addresses {
		var addr string
		if relay {
			// The exit checks its own namespace and exact allowlist. Its
			// private addresses may coincide with this entry's bind address.
			host, port, err := parseTarget(raw)
			if err != nil {
				return fmt.Errorf("target %d: %w", i+1, err)
			}
			addr = net.JoinHostPort(host, strconv.Itoa(port))
		} else {
			var err error
			addr, err = c.target(raw)
			if err != nil {
				return fmt.Errorf("target %d: %w", i+1, err)
			}
		}
		if i == 0 && addr != c.Target {
			return errors.New("first target pool address must match the listener target")
		}
		if slices.Contains(p.Addresses[:i], addr) {
			return errors.New("duplicate target pool address")
		}
		p.Addresses[i] = addr
	}
	c.Targets = &p
	return nil
}

// Keep TCP and UDP rotations independent even when they share a listener.
type targetCursor struct{ tcp, udp atomic.Uint64 }

func (c *targetCursor) order(p *spec.TargetPool, network string, source netip.Addr) []int {
	n := len(p.Addresses)
	var start uint64
	switch p.Strategy {
	case "round_robin":
		cursor := &c.tcp
		if network == "udp" {
			cursor = &c.udp
		}
		start = cursor.Add(1) - 1
	case "random":
		return rand.Perm(n)
	case "ip_hash":
		h := fnv.New64a()
		_, _ = h.Write(source.Unmap().AsSlice())
		start = h.Sum64()
	}
	first := int(start % uint64(n))
	order := make([]int, n)
	for i := range order {
		order[i] = (first + i) % n
	}
	return order
}

// Call once per admitted TCP stream or source UDP session. A successful
// dial commits to the chosen peer before any transport or application I/O.
func (w *worker) dialTarget(parent context.Context, network string, source netip.Addr) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(parent, dialTimeout)
	defer cancel()
	policy := w.policy.Load()
	p := policy.Targets
	if p == nil {
		return w.dialContext(ctx, network, policy.Target, source)
	}
	order := w.cursor.order(p, network, source)
	if p.ProbeSeconds > 0 {
		order = w.targets.rank(p, order)
		if len(order) == 0 {
			return nil, errors.New("no eligible TCP destination")
		}
	}
	deadline, _ := ctx.Deadline()
	var err error
	for i, index := range order {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		// Share the original time budget across all remaining candidates.
		attempt, stop := context.WithTimeout(ctx, time.Until(deadline)/time.Duration(len(order)-i))
		conn, e := w.dialContext(attempt, network, p.Addresses[index], source)
		stop()
		if e == nil {
			return conn, nil
		}
		err = e
	}
	return nil, err
}
