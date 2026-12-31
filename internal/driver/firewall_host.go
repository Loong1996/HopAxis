package driver

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/ingress"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// HostFirewall owns just the two generated, separately namespaced tables.
// The caller serializes operations on one authenticated local connection.
type HostFirewall struct {
	m         Manager
	options   Options
	protected map[int]bool
}

func NewHostFirewall(o Options, protected map[int]bool) *HostFirewall {
	h := &HostFirewall{options: o, protected: protected}
	h.m.kernels.opt = o
	return h
}

func (h *HostFirewall) Inspect(ctx context.Context) []spec.KernelStatus {
	return []spec.KernelStatus{natProbe(ctx, "nftables", h.options.EnableNFT), natProbe(ctx, "iptables", h.options.EnableIPTables)}
}

func (h *HostFirewall) Recover() error {
	return h.m.recoverNAT(h.options)
}

// Re-parse all fields at the privilege boundary. Text from a node is never
// interpolated into an nft or iptables program without canonical validation.
func (h *HostFirewall) prepare(r spec.FirewallRule, g Gate) (*config, error) {
	bad := errors.New("宿主机拒绝不完整、越权或不安全的网络规则")
	name := strings.TrimSuffix(r.Driver, "-managed")
	if !(name == "nftables" && h.options.EnableNFT || name == "iptables" && h.options.EnableIPTables) ||
		ingress.Protected(r.Port) || h.protected[r.Port] || len(r.ID) == 0 || len(r.ID) > 256 ||
		(r.Protocol != "tcp" && r.Protocol != "udp" && r.Protocol != "both") || len(r.Allow) == 0 || len(r.Allow) > 4096 {
		return nil, bad
	}
	address, err := netip.ParseAddr(r.Bind)
	if err != nil || !address.Is4() || address.String() != r.Bind || !address.IsGlobalUnicast() || !isLocal(address) {
		return nil, bad
	}
	for _, source := range r.Allow {
		if ip, err := netip.ParseAddr(source); err == nil && ip.Is4() && ip.String() == source {
			continue
		}
		net, e := netip.ParsePrefix(source)
		if e != nil || !net.Addr().Is4() || net.Masked() != net || net.String() != source {
			return nil, bad
		}
	}
	c := &config{Listener: spec.Listener{ID: r.ID, Driver: r.Driver, Port: r.Port, Protocol: r.Protocol, Bind: r.Bind, Target: r.Target, Allow: r.Allow, Meter: r.Meter},
		address: netip.AddrPortFrom(address, uint16(r.Port)), servicePorts: g.Ports}
	if c.managedNAT() {
		if r.Meter || g.Epoch != "" || r.Target != "" {
			return nil, bad
		}
		for i, proto := range []string{"tcp", "udp"} {
			port := g.Ports[i]
			if r.Protocol != proto && r.Protocol != "both" {
				if port != 0 {
					return nil, bad
				}
			} else if ingress.Protected(port) || h.protected[port] || port == r.Port {
				return nil, bad
			}
		}
	} else if r.Driver != name || g.Ports != [2]int{} || r.Meter != (g.Epoch != "") || len(g.Epoch) > 64 || validateNAT(c) != nil {
		return nil, bad
	}
	return c, nil
}

func (h *HostFirewall) Apply(ctx context.Context, rules []spec.FirewallRule, gates map[string]Gate) ([]Reading, error) {
	m := &h.m
	bad := errors.New("宿主机网络规则、端口或计量标识冲突")
	if len(rules) != len(gates) || len(rules) > 65536 {
		return nil, bad
	}
	next := map[string]*config{}
	counters := map[string]*counter{}
	used := map[netip.AddrPort][2]bool{}
	epochs := map[string]bool{}
	for _, r := range rules {
		g, ok := gates[r.ID]
		if !ok || next[r.ID] != nil {
			return nil, bad
		}
		c, err := h.prepare(r, g)
		if err != nil {
			return nil, err
		}
		next[r.ID] = c
		for i, proto := range []string{"tcp", "udp"} {
			if r.Protocol != proto && r.Protocol != "both" {
				continue
			}
			for _, port := range []int{r.Port, g.Ports[i]} {
				if port == 0 {
					continue
				}
				addr := netip.AddrPortFrom(c.address.Addr(), uint16(port))
				busy := used[addr]
				if busy[i] {
					return nil, bad
				}
				busy[i] = true
				used[addr] = busy
			}
		}
		if r.Meter {
			if epochs[g.Epoch] {
				return nil, bad
			}
			epochs[g.Epoch] = true
			counters[r.ID] = m.counters[r.ID]
			if old := counters[r.ID]; old == nil || old.epoch != g.Epoch {
				counters[r.ID] = &counter{id: r.ID, epoch: g.Epoch, ipBytes: true}
			}
		}
	}
	if err := m.openRequestedNAT(next); err != nil {
		return nil, err
	}
	if m.nft != nil {
		if err := m.nft.replace(ctx, next, counters); err != nil {
			return nil, err
		}
	}
	if m.ipt != nil {
		if err := m.ipt.replace(ctx, next, counters); err != nil {
			if m.nft != nil {
				err = errors.Join(err, m.nft.replace(context.Background(), m.desired, m.counters))
			}
			return nil, err
		}
	}
	previous := m.counters
	m.desired, m.counters = next, counters
	var final []Reading
	for id, v := range previous {
		if counters[id] != v {
			final = append(final, readCounter(v))
		}
	}
	for _, v := range counters {
		final = append(final, readCounter(v))
	}
	return final, nil
}

func readCounter(c *counter) Reading {
	return Reading{Epoch: c.epoch, RX: c.rx.Load(), TX: c.tx.Load(), Incomplete: c.incompleteDay == time.Now().UTC().Format(time.DateOnly)}
}

func (h *HostFirewall) Sample() ([]Reading, error) {
	m := &h.m
	if m.nft != nil {
		m.nft.sampleErr = m.nft.sample(m.nft.meters)
		if m.nft.sampleErr != nil {
			return nil, m.nft.sampleErr
		}
	}
	if m.ipt != nil {
		m.ipt.sampleErr = m.ipt.sample(m.ipt.meter)
		if m.ipt.sampleErr != nil {
			return nil, m.ipt.sampleErr
		}
	}
	result := make([]Reading, 0, len(m.counters))
	for _, c := range m.counters {
		result = append(result, readCounter(c))
	}
	return result, nil
}

func (h *HostFirewall) Health() error {
	if h.m.ipt != nil {
		if e := h.m.ipt.health(); e != nil {
			return e
		}
	}
	if h.m.nft != nil {
		return h.m.nft.health()
	}
	return nil
}

func (h *HostFirewall) Close() error {
	m := &h.m
	var e error
	if m.ipt != nil {
		e = m.ipt.close()
	}
	if m.nft != nil {
		e = errors.Join(e, m.nft.close())
	}
	if e == nil {
		m.desired = nil
		m.counters = nil
	}
	return e
}
