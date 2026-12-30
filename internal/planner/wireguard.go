package planner

import (
	"fmt"
	"net/netip"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A local profile has one inner address. Neither a per-source address alias
// nor a port map can change the identity of a managed WireGuard listener.
type wgSite struct {
	local netip.Addr
	peers map[netip.Addr]string
}

func (s *wgSite) bind(ip, peer netip.Addr, id string) error {
	if s.local.IsValid() && s.local != ip {
		return fmt.Errorf("同一 WireGuard 配置的私网地址与实际出口 IP 不一致")
	}
	s.local = ip
	if found := s.peers[peer]; found != "" && found != id || ip == peer {
		return fmt.Errorf("相邻 WireGuard 节点的私网 IP 重复")
	}
	s.peers[peer] = id
	if len(s.peers) > 64 {
		return fmt.Errorf("单个 WireGuard 配置最多支持 64 个对端")
	}
	return nil
}

func validateWireGuardPlan(c spec.Catalog, plan *spec.Plan) error {
	relays := make(map[string]*spec.Listener)
	for i := range plan.Listeners {
		l := &plan.Listeners[i]
		if l.WireGuard == "" {
			continue
		}
		if l.Role == "transit" {
			relays[l.ID] = l
		} else if l.Tunnel == nil && l.FXP == nil {
			ep, err := netip.ParseAddrPort(l.Target)
			if err != nil || !spec.WireGuardIP(ep.Addr()) {
				return fmt.Errorf("线路 %s 的 WireGuard 下一跳必须使用私网 IP", l.ServiceID)
			}
		}
	}
	if len(relays) == 0 {
		return nil
	}
	sources := make(map[string]netip.Addr)
	for _, n := range c.Nodes {
		source := n.EgressIP
		if source == "" {
			source = n.Address
		}
		sources[n.ID], _ = netip.ParseAddr(source)
	}
	type siteID struct{ profile, node string }
	sites := map[siteID]*wgSite{}
	site := func(l *spec.Listener) *wgSite {
		key := siteID{l.WireGuard, l.NodeID}
		if sites[key] == nil {
			sites[key] = &wgSite{peers: map[netip.Addr]string{}}
		}
		return sites[key]
	}
	edge := func(from *spec.Listener, tunnel *spec.Tunnel) (*spec.Listener, error) {
		to := relays[tunnel.RelayID]
		if to == nil || to.WireGuard != from.WireGuard {
			return nil, fmt.Errorf("节点 %s 的 WireGuard 下一跳未使用同名配置", from.NodeID)
		}
		addr, err := netip.ParseAddrPort(tunnel.Endpoint)
		src, dst := sources[from.NodeID], addr.Addr()
		if from.WGVersion != 0 {
			src = plan.ManagedWG[from.WireGuard][from.NodeID].Local
		}
		if err != nil || !spec.WireGuardIP(src) || !spec.WireGuardIP(dst) || src.BitLen() != dst.BitLen() {
			return nil, fmt.Errorf("WireGuard %s → %s 的实际出口 IP 和下一跳必须使用同地址族的私网 IP", from.NodeID, to.NodeID)
		}
		bind, err := netip.ParseAddr(to.Bind)
		if err != nil || bind.BitLen() != dst.BitLen() || (!bind.IsUnspecified() && bind != dst) || int(addr.Port()) != to.Port {
			return nil, fmt.Errorf("WireGuard 节点 %s 的私网地址或端口与监听不一致，请检查绑定和 NAT 映射", to.NodeID)
		}
		if _, ok := slices.BinarySearch(to.Allow, netip.PrefixFrom(src, src.BitLen()).String()); !ok {
			return nil, fmt.Errorf("WireGuard 节点 %s 未授权来源 %s", to.NodeID, from.NodeID)
		}
		if err := site(from).bind(src, dst, to.NodeID); err != nil {
			return nil, fmt.Errorf("节点 %s · %w", from.NodeID, err)
		}
		if err := site(to).bind(dst, src, from.NodeID); err != nil {
			return nil, fmt.Errorf("节点 %s · %w", to.NodeID, err)
		}
		return to, nil
	}

	// Check each possible path from its own upstream, including candidates
	// that appear only in a standby chain.
	for i := range plan.Listeners {
		l := &plan.Listeners[i]
		if l.PrivateFXP() {
			switch {
			case l.FXPRelayNext != "":
				if _, e := edge(l, &spec.Tunnel{RelayID: l.FXPRelayNext, Endpoint: l.Target}); e != nil {
					return e
				}
			case l.Role == "entry" && l.FXP != nil:
				for _, branch := range append([]spec.FXPLink{*l.FXP}, l.FXPAlternates...) {
					id := branch.LinkID
					if branch.Routed {
						id = branch.Next
					}
					if _, e := edge(l, &spec.Tunnel{RelayID: id, Endpoint: branch.Endpoint}); e != nil {
						return e
					}
				}
			}
			continue
		}
		if l.WireGuard != "" && l.Strategy == "reverse-exit" {
			if l.Tunnel == nil {
				return fmt.Errorf("WireGuard 回连缺少入口配置")
			}
			carrier, err := edge(l, l.Tunnel)
			if err != nil {
				return err
			}
			if carrier.Strategy != "reverse-accept" {
				return fmt.Errorf("反向承载未绑定到对应入口")
			}
			continue
		}
		if l.WireGuard == "" || l.Role != "entry" || l.Tunnel == nil || l.Strategy == "reverse" {
			continue
		}
		check := func(hops, exits []spec.Tunnel) error {
			prev := l
			for j := range hops {
				relay, err := edge(prev, &hops[j])
				if err != nil {
					return err
				}
				prev = relay
			}
			for j := range exits {
				if _, err := edge(prev, &exits[j]); err != nil {
					return err
				}
			}
			return nil
		}
		if err := check(l.RelayChain, append([]spec.Tunnel{*l.Tunnel}, l.Alternatives...)); err != nil {
			return err
		}
		for _, path := range l.RelayPaths {
			if err := check(path.RelayChain, path.Exits); err != nil {
				return err
			}
		}
	}
	return nil
}
