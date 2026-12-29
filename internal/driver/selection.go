package driver

import (
	"context"
	"errors"
	"net"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// exitSet never outlives its ingress listener. Each candidate has its own
// pinned CA, identity and authorization; credentials are never exchanged.
type exitSet struct {
	dispatch *dispatchMask
	mu       sync.Mutex
	mode     string
	choices  []*config
	tcp, udp ranking
	latest   int
	path     int
	latency  time.Duration
}
type ranking struct {
	cursor int
	data   []performance
}
type performance struct {
	cost  time.Duration
	tried time.Time
	retry time.Time
}

func (c *config) validateStrategy() error {
	if t := c.Tunnel; t != nil {
		if t.Carrier != "" {
			if c.Driver != "gost" || strings.HasPrefix(c.Strategy, "reverse") {
				return errors.New("custom carriers require a forward GOST tunnel")
			}
			if c.exit() && c.Role != "transit" || !c.exit() && (c.Role != "entry" || len(t.Targets) > 0) {
				return errors.New("invalid GOST carrier role or destination grants")
			}
		}
		// All choices of one listener use the same wire format. This also
		// prevents a missing carrier on a standby path silently using TLS.
		mismatch := func(peer spec.Tunnel) bool { return peer.Carrier != t.Carrier }
		if slices.ContainsFunc(c.RelayChain, mismatch) || slices.ContainsFunc(c.Alternatives, mismatch) {
			return errors.New("mismatched GOST relay carrier")
		}
		for _, path := range c.RelayPaths {
			if slices.ContainsFunc(path.RelayChain, mismatch) || slices.ContainsFunc(path.Exits, mismatch) {
				return errors.New("mismatched standby GOST relay carrier")
			}
		}
	}
	if c.RelayHop && (c.Driver != "gost" || c.Role != "transit" || c.Strategy != "" || !c.exit() ||
		c.Tunnel.RelayID != c.ID || c.Tunnel.Protocol != "tcp" || len(c.Tunnel.Targets) > 8) {
		return errors.New("invalid fixed relay hop")
	}
	mode, chained := strings.CutPrefix(c.Strategy, "chain-")
	if chained != (len(c.RelayChain) > 0) || len(c.RelayChain) > 8 {
		return errors.New("fixed relay chain requires an explicit chain strategy and 1 to 8 hops")
	}
	mode, backup := strings.CutPrefix(mode, "backup-")
	if backup != (len(c.RelayPaths) > 0) || backup && !chained || len(c.RelayPaths) >= spec.MaxRelayPaths {
		return errors.New("relay backups require an explicit chain backup strategy")
	}
	if c.Strategy == "" {
		if len(c.Alternatives) != 0 {
			return errors.New("exit alternatives need an explicit strategy")
		}
		return nil
	}
	if c.Driver != "gost" || c.Tunnel == nil || c.Tunnel.RelayID == "" {
		return errors.New("policy requires a dedicated GOST tunnel")
	}
	switch mode {
	case "fixed":
		if !chained || c.Role != "entry" || len(c.Alternatives) != 0 || c.exit() || c.ID == c.Tunnel.RelayID {
			return errors.New("fixed relay chain requires one exit")
		}
	case "round_robin", "failover", "latency":
		if c.Role != "entry" || len(c.Alternatives) < 1 || len(c.Alternatives) > 7 || c.exit() || c.ID == c.Tunnel.RelayID {
			return errors.New("invalid exit count or role")
		}
	case "reverse", "reverse-accept", "reverse-exit":
		if chained || len(c.Alternatives) != 0 {
			return errors.New("reverse mode requires one exit")
		}
		switch c.Strategy {
		case "reverse":
			if c.Role != "entry" || c.exit() {
				return errors.New("invalid reverse entry")
			}
		case "reverse-accept":
			if c.Role != "transit" || !c.exit() || c.ID != c.Tunnel.RelayID || len(c.Tunnel.Targets) != 1 {
				return errors.New("invalid reverse carrier")
			}
		case "reverse-exit":
			if c.Role != "transit" || c.Port != 0 || len(c.Allow) > 0 || c.exit() || !slices.Equal(c.Tunnel.Targets, []string{c.Target}) {
				return errors.New("invalid outbound reverse connector")
			}
		}
	default:
		return errors.New("unknown exit strategy")
	}
	return nil
}

func (c *config) prepareAlternatives() error {
	if c.Strategy == "reverse-exit" {
		c.targets = map[string]bool{c.Target: true}
	}
	if len(c.Alternatives) == 0 && len(c.RelayChain) == 0 {
		return nil
	}
	if err := c.prepareRelayChoices(); err != nil {
		return err
	}
	if len(c.RelayPaths) > 0 {
		return c.prepareRelayPaths()
	}
	return nil
}

func (c *config) prepareRelayChoices() error {
	if len(c.Tunnel.Targets) != 0 {
		return errors.New("relay clients cannot specify a server allowlist")
	}
	seenID := map[string]bool{c.ID: true, c.Tunnel.RelayID: true}
	c.RelayChain = slices.Clone(c.RelayChain)
	for i := range c.RelayChain {
		t := &c.RelayChain[i]
		if t.RelayID == "" || seenID[t.RelayID] || t.Endpoint == "" || t.Protocol != "tcp" || len(t.Targets) != 0 {
			return errors.New("invalid or duplicate fixed relay")
		}
		// Each hop authenticates a TCP stream to the next hop. Only the
		// first endpoint is dialed in the entry's own network namespace.
		hop := &config{address: c.address, Listener: spec.Listener{
			Port: c.Port, Protocol: "tcp", Target: c.Target, Tunnel: t, RelayChain: c.RelayChain[:i],
		}}
		if e := hop.prepareTunnel(); e != nil {
			return e
		}
		seenID[t.RelayID] = true
		c.relayChain = append(c.relayChain, hop)
	}
	c.Alternatives = slices.Clone(c.Alternatives)
	seenAddr := map[string]bool{c.Tunnel.Endpoint: true}
	for i := range c.Alternatives {
		t := &c.Alternatives[i]
		if t.RelayID == "" || seenID[t.RelayID] || t.Endpoint == "" || len(t.Targets) != 0 {
			return errors.New("invalid or duplicate relay ID")
		}
		v := *c
		v.Alternatives = nil
		v.RelayPaths = nil
		v.additional = nil
		v.Tunnel = t
		if e := v.prepareTunnel(); e != nil {
			return e
		}
		key := strings.ToLower(t.Endpoint)
		if seenAddr[key] {
			return errors.New("duplicate relay endpoint")
		}
		seenAddr[key], seenID[t.RelayID] = true, true
		c.additional = append(c.additional, &v)
	}
	return nil
}

func newExitSet(c *config) *exitSet {
	if len(c.additional) == 0 && len(c.relayBackups) == 0 {
		return nil
	}
	choices := append([]*config{c}, c.additional...)
	mode := strings.TrimPrefix(strings.TrimPrefix(c.Strategy, "chain-"), "backup-")
	return &exitSet{mode: mode, choices: choices, latest: -1, tcp: ranking{data: make([]performance, len(choices))}, udp: ranking{data: make([]performance, len(choices))}}
}
func (s *exitSet) rank(network string) *ranking {
	if network == "udp" {
		return &s.udp
	}
	return &s.tcp
}
func (s *exitSet) order(network string, now time.Time) []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.rank(network)
	n := len(r.data)
	active, cooling := make([]int, 0, n), make([]int, 0, n)
	blocked := s.dispatch.snapshot()
	for i := 0; i < n; i++ {
		idx := i
		if s.mode == "round_robin" {
			idx = (i + r.cursor) % n
		}
		if n > 1 && len(blocked) > 0 && blocked[s.choices[idx].Tunnel.RelayID] {
			continue
		}
		if now.Before(r.data[idx].retry) {
			cooling = append(cooling, idx)
		} else {
			active = append(active, idx)
		}
	}
	r.cursor = (r.cursor + 1) % n
	if s.mode == "latency" {
		// Occasionally use a real new connection for a stale alternative.
		// Do not synthesize upstream probes or duplicate any user payload.
		sort.SliceStable(active, func(i, j int) bool {
			a, b := r.data[active[i]], r.data[active[j]]
			staleA, staleB := now.Sub(a.tried) > 45*time.Second, now.Sub(b.tried) > 45*time.Second
			if staleA != staleB {
				return staleA
			}
			if staleA {
				return a.tried.Before(b.tried)
			}
			if (a.cost == 0) != (b.cost == 0) {
				return b.cost == 0
			}
			return a.cost < b.cost
		})
	}
	order := append(active, cooling...)
	if len(order) > 0 {
		r.data[order[0]].tried = now
	}
	return order
}
func (s *exitSet) record(network string, index int, elapsed time.Duration, ok bool, now time.Time) {
	s.recordPath(network, index, 0, elapsed, ok, now)
}
func (s *exitSet) recordPath(network string, index, path int, elapsed time.Duration, ok bool, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item := &s.rank(network).data[index]
	item.tried = now
	if !ok {
		item.retry = now.Add(5 * time.Second)
		return
	}
	item.retry = time.Time{}
	if item.cost == 0 {
		item.cost = elapsed
	} else {
		item.cost = (item.cost*3 + elapsed) / 4
	}
	s.latest = index
	s.path = path
	s.latency = item.cost
}
func (s *exitSet) dial(ctx context.Context, d *net.Dialer, network, target string) (net.Conn, error) {
	order := s.order(network, time.Now())
	if len(order) == 0 {
		return nil, errors.New("所有出口均因流量额度暂停接收新会话")
	}
	var err error
	for i, index := range order {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		attempt := dialTimeout
		if deadline, ok := ctx.Deadline(); ok {
			attempt = time.Until(deadline) / time.Duration(len(order)-i)
		}
		child, cancel := context.WithTimeout(ctx, attempt)
		started := time.Now()
		conn, path, e := s.choices[index].dialRelayPaths(child, d, network, target)
		cancel()
		s.recordPath(network, index, path, time.Since(started), e == nil, time.Now())
		if e == nil {
			return conn, nil
		}
		err = e
	}
	return nil, err
}
func (m *Manager) ExitStatus() []spec.ExitStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []spec.ExitStatus
	for id, w := range m.running {
		if w.cfg.Role != "entry" || w.exits == nil && w.cfg.Strategy != "reverse" {
			continue
		}
		st := spec.ExitStatus{ListenerID: id, ServiceID: w.cfg.ServiceID, Branch: -1}
		if s := w.exits; s != nil {
			s.mu.Lock()
			st.Branch = s.latest
			st.RelayPath = s.path
			st.LatencyMS = s.latency.Milliseconds()
			s.mu.Unlock()
		} else if w.cfg.Strategy == "reverse" {
			st.Connected = w.slots.reverse.connected(w.cfg.Tunnel.RelayID)
			if st.Connected {
				st.Branch = 0
			}
		}
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ListenerID < out[j].ListenerID })
	return out
}
