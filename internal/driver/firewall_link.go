package driver

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// ErrFirewallDisconnected permits a bounded re-attach with the last
// committed assignment. A policy rejection or observed drift is never retried.
var ErrFirewallDisconnected = errors.New("未连接受信任的宿主机网络服务")

// FirewallLink transfers typed NAT rules to the local supervisor. Network
// workers, per-user quotas and admission remain in the unprivileged Node.
type FirewallLink interface {
	Status(string) (spec.KernelStatus, bool)
	Apply(context.Context, *spec.HostPermit, []spec.FirewallRule, map[string]Gate) ([]Reading, error)
	Discard(context.Context, *spec.HostPermit) ([]Reading, error)
	Health() error
	Sample() ([]Reading, error)
}

type Gate struct {
	Ports [2]int
	Epoch string
}

type Reading struct {
	Epoch      string
	RX, TX     uint64
	Incomplete bool
}

type permitKey struct{}

func WithFirewallPermit(ctx context.Context, p *spec.HostPermit) context.Context {
	return context.WithValue(ctx, permitKey{}, p)
}

type linkedNAT struct {
	link    FirewallLink
	permit  *spec.HostPermit
	active  bool
	samples map[string]Reading
	err     error
}

// AttachFirewall can recover when the host service starts after the node.
// Never switch the execution context of an already owned local table.
func (m *Manager) AttachFirewall(link FirewallLink) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || link == nil || m.nft != nil || m.ipt != nil {
		return false
	}
	m.remote.link = link
	return true
}

func (m *Manager) consumeFirewall(readings []Reading) {
	now := time.Now().UTC().Format(time.DateOnly)
	byEpoch := make(map[string]Reading, len(readings))
	for _, r := range readings {
		byEpoch[r.Epoch] = r
	}
	for _, c := range m.counters {
		if !c.ipBytes {
			continue
		}
		r, ok := byEpoch[c.epoch]
		previous := m.remote.samples[c.epoch]
		if !ok || r.Incomplete || previous.RX > r.RX || previous.TX > r.TX {
			c.incompleteDay = now
		}
		if !ok {
			continue
		}
		if previous.RX > r.RX || previous.TX > r.TX {
			previous = Reading{}
		}
		c.rx.Add(r.RX - previous.RX)
		c.tx.Add(r.TX - previous.TX)
	}
	m.remote.samples = byEpoch
}

func (m *Manager) syncFirewall(ctx context.Context, next map[string]*config, counters map[string]*counter) error {
	f := &m.remote
	if f.link == nil {
		return m.openRequestedNAT(next)
	}
	var rules []spec.FirewallRule
	var gates map[string]Gate
	for _, c := range next {
		if r, ok := spec.FilterRule(c.Listener); ok {
			rules = append(rules, r)
			if gates == nil {
				gates = map[string]Gate{}
			}
			g := Gate{Ports: c.servicePorts}
			if r.Meter {
				g.Epoch = counters[c.ID].epoch
			}
			gates[r.ID] = g
		}
	}
	if !f.active && len(rules) == 0 {
		return nil
	}
	p, ok := ctx.Value(permitKey{}).(*spec.HostPermit)
	if !ok {
		p = f.permit
	}
	var readings []Reading
	var err error
	switch {
	case p != nil:
		slices.SortFunc(rules, func(a, b spec.FirewallRule) int { return strings.Compare(a.ID, b.ID) })
		readings, err = f.link.Apply(ctx, p, rules, gates)
	case ok && len(rules) == 0 && f.active && f.permit != nil:
		readings, err = f.link.Discard(ctx, f.permit)
	default:
		return errors.New("需要升级控制器并重新确认宿主机网络规则")
	}
	if err != nil {
		return err
	}
	m.consumeFirewall(readings)
	// A removed epoch's final kernel sample has been settled before retiring
	// its Node counter. Do not retain totals indefinitely.
	active := make(map[string]bool, len(gates))
	for _, g := range gates {
		active[g.Epoch] = true
	}
	maps.DeleteFunc(f.samples, func(k string, _ Reading) bool { return !active[k] })
	f.active, f.permit, f.err = len(rules) != 0, p, nil
	return nil
}

func (m *Manager) sampleFirewall() {
	if !m.remote.active {
		return
	}
	r, err := m.remote.link.Sample()
	m.remote.err = err
	if err != nil {
		for _, c := range m.counters {
			if c.ipBytes {
				c.incompleteDay = time.Now().UTC().Format(time.DateOnly)
			}
		}
		return
	}
	m.consumeFirewall(r)
}
