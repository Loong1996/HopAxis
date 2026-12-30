package driver

import (
	"context"
	"errors"
	"net"
	"net/netip"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func (m *Manager) prepareWG(c *config) error {
	if c.FXPRelayNext != "" && (c.WireGuard == "" || c.Driver != "native" || c.Role != "transit") {
		return errors.New("FXP 专网中转缺少授权")
	}
	if c.WireGuard == "" {
		if c.Tunnel.WireGuardCarrier() {
			return errors.New("GOST TCP 必须使用受管 WireGuard 专网")
		}
		return nil
	}
	if m.managedWG[c.WireGuard].ManagedVersion != c.WGVersion {
		return errors.New("托管专网版本与监听不匹配，请同步后重试")
	}
	n := m.wire[c.WireGuard]
	if n == nil {
		return errors.New("未配置 WireGuard 网络或与出口策略不兼容")
	}
	c.wire = n
	if c.PrivateFXP() {
		return c.validateFXPNetwork()
	}
	switch {
	case (c.Driver == "gost" || c.ReverseFXP()) && c.Strategy == "reverse-exit":
		if c.Tunnel == nil || !n.CanDialPeer(c.Tunnel.Endpoint) || n.CanDialGOST(c.Tunnel.Endpoint) {
			return errors.New("WireGuard 回连入口或端口未授权")
		}
	case (c.Driver == "gost" || c.ReverseFXP()) && c.Strategy == "reverse":
		if c.Tunnel == nil {
			return errors.New("缺少反向入口")
		}
		ep, e := netip.ParseAddrPort(c.Tunnel.Endpoint)
		if e != nil || ep.Addr() != n.Local || !n.CanListen(ep.Port()) {
			return errors.New("反向入口不属于本机 WireGuard 私网或端口不可用")
		}
	case c.Driver == "native" && c.Role == "entry" && c.Tunnel == nil:
		// Do not expose a dedicated Relay port as a raw TCP target.
		if !n.CanDial(c.Target) || n.CanDialGOST(c.Target) && c.Protocol != "udp" {
			return errors.New("未授权 WireGuard 私网落地")
		}
	case c.Driver == "gost" && c.Role == "entry" && c.Tunnel != nil && !c.exit():
		// Direct choices all need a local grant. Nested endpoints are
		// dialed by the immediately preceding relay, never by this entry.
		check := func(address string, adjacent bool) bool {
			if c.Tunnel.WireGuardCarrier() {
				return adjacent && n.CanDialGOST(address)
			}
			ep, err := netip.ParseAddrPort(address)
			return err == nil && spec.WireGuardIP(ep.Addr()) && ep.Addr().BitLen() == n.Local.BitLen() &&
				ep.Port() != 0 && (!adjacent || n.CanDialPeer(address))
		}
		for i, hop := range c.RelayChain {
			if !check(hop.Endpoint, i == 0) {
				return errors.New("WireGuard 私网中转地址无效或首跳未授权")
			}
		}
		direct := len(c.RelayChain) == 0
		if !check(c.Tunnel.Endpoint, direct) {
			return errors.New("WireGuard 私网出口地址无效或未授权")
		}
		for _, alt := range c.Alternatives {
			if !check(alt.Endpoint, direct) {
				return errors.New("WireGuard 备用出口地址无效或未授权")
			}
		}
		for _, path := range c.RelayPaths {
			for i, hop := range path.RelayChain {
				if !check(hop.Endpoint, i == 0) {
					return errors.New("WireGuard 备用中转地址无效或首跳未授权")
				}
			}
			for _, exit := range path.Exits {
				if !check(exit.Endpoint, false) {
					return errors.New("WireGuard 备用中转路径的出口地址无效")
				}
			}
		}
	case c.Driver == "gost" && c.Role == "transit" && c.exit():
		bind := c.address.Addr()
		if (bind != n.Local && !bind.IsUnspecified()) || bind.BitLen() != n.Local.BitLen() ||
			len(c.hosts) == 0 || len(c.hosts) != len(c.Allow) {
			return errors.New("WireGuard 监听地址须匹配本机私网，来源须逐个指定对端 IP")
		}
		for source := range c.hosts {
			if !n.CanAccept(source, c.address.Port()) || c.Tunnel.WireGuardCarrier() && !n.CanAcceptGOST(source, c.address.Port()) {
				return errors.New("WireGuard 私网监听端口未授权给所有指定对端")
			}
		}
		if c.RelayHop {
			for _, endpoint := range c.Tunnel.Targets {
				if !n.CanDialPeer(endpoint) || n.CanDialGOST(endpoint) {
					return errors.New("WireGuard 中转的下一跳未获本机授权")
				}
			}
		}
	default:
		return errors.New("WireGuard 只允许私网直转和正向 GOST 共享中转")
	}
	return nil
}

func (c *config) privateRelayPeer(conn net.Conn) bool {
	from, err := netip.ParseAddrPort(conn.RemoteAddr().String())
	return err == nil && c.accepts(from.Addr()) && c.wire.CanAcceptGOST(from.Addr(), c.address.Port())
}

// Only a WireGuard peer explicitly authorized in the local file may reach
// the relay. Check the current listener ACL separately from local grants.
func (w *worker) acceptPrivate() {
	for {
		conn, e := w.private.Accept()
		if e != nil {
			w.serveError(e)
			return
		}
		from, e := netip.ParseAddrPort(conn.RemoteAddr().String())
		if e != nil || !w.policy.Load().accepts(from.Addr()) || w.ctx.Err() != nil {
			conn.Close()
			continue
		}
		select {
		case w.slots.tcp <- struct{}{}:
			if w.cfg.PrivateFXP() {
				w.slots.opened.Add(1)
				w.wg.Go(func() { w.forwardClient(conn) })
				continue
			}
			w.wg.Go(func() {
				defer func() { <-w.slots.tcp }()
				defer conn.Close()
				stop := context.AfterFunc(w.ctx, func() { conn.Close() })
				defer stop()
				if w.cfg.Strategy == "reverse-accept" {
					w.acceptReverse(conn)
				} else {
					w.serveRelay(conn)
				}
			})
		default:
			conn.Close()
		}
	}
}
