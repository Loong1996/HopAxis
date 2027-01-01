package driver

import (
	"context"
	"errors"
	"hash/fnv"
	"math/rand/v2"
	"net"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// An exitSet is scoped to a single entry worker. Credentials and session
// retirement are bound to individual branches, independently of ranking.
type exitSet struct {
	dispatch       *dispatchMask
	nativeSessions []ingressSessions
	mu             sync.Mutex
	mode           string
	choices        []*config
	tcp, udp       ranking
	retried        bool
	latest         int
	path           int
	latency        time.Duration
}
type ranking struct {
	cursor    int
	preferred int
	data      []performance
}
type performance struct {
	cost  time.Duration
	tried time.Time
	retry time.Time
}

func (c *config) validateStrategy() error {
	if c.Native != nil {
		if c.Driver != "native" || c.WireGuard != "" || c.Targets != nil || c.Stream != nil || c.Tunnel != nil ||
			c.FXP != nil || c.RelayHop || c.FXPRelayNext != "" ||
			len(c.RelayChain)+len(c.RelayPaths)+len(c.FXPAlternates)+len(c.Alternatives) != 0 ||
			c.Transport != nil && (c.Transport.TLSServerName != "" || c.Transport.WebSocketPath != "") {
			return errors.New("incompatible native exit settings")
		}
		return nil
	}
	if c.Stream != nil {
		return nil
	}
	if c.routedChild() {
		n := len(c.FXPAlternates)
		if c.Tunnel != nil || c.RelayHop || len(c.RelayChain)+len(c.RelayPaths)+len(c.Alternatives) != 0 || n > 7 || n == 0 && c.Strategy != "" || n > 0 && !slices.Contains([]string{"random", "ip_hash", "round_robin", "failover", "latency"}, c.Strategy) {
			return errors.New("invalid FXP branch strategy")
		}
		return nil
	}
	if len(c.FXPAlternates) != 0 {
		return errors.New("unexpected FXP branch")
	}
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
	if (c.Driver != "gost" && !c.ReverseFXP()) || c.Tunnel == nil || c.Tunnel.RelayID == "" {
		return errors.New("policy requires a dedicated GOST tunnel")
	}
	switch mode {
	case "fixed":
		if !chained || c.Role != "entry" || len(c.Alternatives) != 0 || c.exit() || c.ID == c.Tunnel.RelayID {
			return errors.New("fixed relay chain requires one exit")
		}
	case "round_robin", "failover", "latency", "ip_hash", "random":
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
	if len(c.additional) == 0 && len(c.relayBackups) == 0 && !c.routedChild() {
		return nil
	}
	choices := append([]*config{c}, c.additional...)
	mode := spec.ExitMode(c.Strategy)
	s := &exitSet{mode: mode, choices: choices, latest: -1, tcp: ranking{data: make([]performance, len(choices))}, udp: ranking{data: make([]performance, len(choices))}}
	if c.nativeEdge != nil {
		s.nativeSessions = make([]ingressSessions, len(choices))
	}
	return s
}
func (s *exitSet) rank(network string) *ranking {
	if network == "udp" {
		return &s.udp
	}
	return &s.tcp
}
func (s *exitSet) order(network string, now time.Time, from ...netip.Addr) []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.rank(network)
	n := len(r.data)
	active, cooling := make([]int, 0, n), make([]int, 0, n)
	blocked := s.dispatch.snapshot()
	native := s.choices[0].Native
	checkTCP := native != nil && native.ProbeSeconds > 0 && network == "tcp"
	for i := 0; i < n; i++ {
		idx := i
		if s.mode == "round_robin" {
			idx = (i + r.cursor) % n
		}
		if n > 1 && (len(blocked) > 0 || checkTCP) {
			id := s.choices[idx].branchID()
			if blocked[id] || checkTCP && s.dispatch.downstreamDown(id, now) {
				continue
			}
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
	// Only the validated client address participates. Never hash the source
	// port, which changes between TCP connections and NAT mappings.
	if s.mode == "ip_hash" || s.mode == "random" {
		var addr netip.Addr
		if len(from) > 0 {
			addr = from[0].Unmap()
		}
		if s.mode == "ip_hash" && !addr.IsValid() {
			return nil
		}
		orderCandidates(s.mode, addr, active, s.choices)
		orderCandidates(s.mode, addr, cooling, s.choices)
	}
	if native != nil && native.NoFailback {
		if i := slices.Index(active, r.preferred); i > 0 {
			copy(active[1:i+1], active[:i])
			active[0] = r.preferred
		}
	}
	order := append(active, cooling...)
	if len(order) > 0 {
		// Advance past the actual first choice. An excluded branch must not
		// donate its turn to its neighbor on every rotation.
		if native != nil && s.mode == "round_robin" {
			r.cursor = (order[0] + 1) % n
		}
		r.data[order[0]].tried = now
	}
	return order
}

// Rendezvous hashing preserves the winner when unrelated members leave.
func orderCandidates(mode string, addr netip.Addr, eligible []int, choices []*config) {
	if len(eligible) < 2 {
		return
	}
	if mode == "random" {
		rand.Shuffle(len(eligible), func(i, j int) { eligible[i], eligible[j] = eligible[j], eligible[i] })
		return
	}
	var scores [8]uint64
	for _, i := range eligible {
		h := fnv.New64a()
		h.Write([]byte(choices[i].branchID()))
		h.Write(addr.Unmap().AsSlice())
		// Mix the stable identifier and address before ordering adjacent IDs.
		v := h.Sum64()
		v = (v ^ (v >> 30)) * 0xbf58476d1ce4e5b9
		v = (v ^ (v >> 27)) * 0x94d049bb133111eb
		scores[i] = v ^ (v >> 31)
	}
	sort.SliceStable(eligible, func(i, j int) bool { return scores[eligible[i]] > scores[eligible[j]] })
}
func (s *exitSet) record(network string, index int, elapsed time.Duration, ok bool, now time.Time) {
	s.recordPath(network, index, 0, elapsed, ok, now)
}
func (s *exitSet) recordPath(network string, index, path int, elapsed time.Duration, ok bool, now time.Time, retry ...bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item := &s.rank(network).data[index]
	item.tried = now
	if !ok {
		cooldown := 5 * time.Second
		if c := s.choices[index].Native; c != nil && c.RetrySeconds > 0 {
			cooldown = time.Duration(c.RetrySeconds) * time.Second
		}
		item.retry = now.Add(cooldown)
		return
	}
	item.retry = time.Time{}
	s.rank(network).preferred = index
	if item.cost == 0 {
		item.cost = elapsed
	} else {
		item.cost = (item.cost*3 + elapsed) / 4
	}
	s.retried = len(retry) > 0 && retry[0]
	s.latest = index
	s.path = path
	s.latency = item.cost
}
func (s *exitSet) dial(ctx context.Context, d *net.Dialer, network, target string, source netip.Addr) (net.Conn, error) {
	order := s.order(network, time.Now(), source)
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
		s.recordPath(network, index, path, time.Since(started), e == nil, time.Now(), i > 0)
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
		if w.cfg.Native != nil && w.cfg.Role == "transit" && w.nativeDownUntil.Load() > time.Now().Unix() {
			out = append(out, spec.ExitStatus{ListenerID: id, State: spec.NativeTCPDown, Branch: -1})
			continue
		}
		if w.cfg.Strategy == "reverse-exit" {
			index := w.reverseState.Load()
			label := [...]string{"waiting", "connecting", "unreachable", "authenticating", "connected", "reconnecting"}[index]
			out = append(out, spec.ExitStatus{ListenerID: id, ServiceID: w.cfg.ServiceID, Branch: -1, Connected: index == 4, State: label})
			continue
		}
		pool := w.policy.Load().Targets
		checking := pool != nil && pool.ProbeSeconds > 0
		if w.cfg.Role != "entry" || !checking && w.exits == nil && w.cfg.Strategy != "reverse" {
			continue
		}
		st := spec.ExitStatus{ListenerID: id, ServiceID: w.cfg.ServiceID, Branch: -1}
		if s := w.exits; s != nil {
			s.mu.Lock()
			st.Retried = s.retried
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
		if checking {
			w.targets.report(pool, &st)
		}
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ListenerID < out[j].ListenerID })
	return out
}
