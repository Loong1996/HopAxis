package wgtunnel

import (
	"errors"
	"net"
	"net/netip"
)

// The diagnostic socket uses the userspace stack exclusively. Expose
// neither unrestricted packet I/O nor the stack to the caller. A sender
// can reach only an approved adjacent peer's exact port. A receiver can
// answer only the source address authorized for this private port.
func (n *Network) DiagnosticPackets(peer netip.Addr, port uint16, receive bool) (net.PacketConn, error) {
	refused := errors.New("WireGuard 私网测速对端或端口未授权")
	if n == nil || !peer.IsValid() || peer.Is4In6() || !peer.IsPrivate() || peer.Zone() != "" || port < 1024 {
		return nil, refused
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return nil, refused
	}
	bind := uint16(0)
	target := netip.AddrPortFrom(peer, port)
	if receive {
		if !n.CanAccept(peer, port) || n.CanAcceptGOST(peer, port) {
			return nil, refused
		}
		bind = port
	} else if !n.CanDialPeer(target.String()) || n.CanDialGOST(target.String()) {
		return nil, refused
	}
	datagrams, e := n.stack.ListenUDPAddrPort(netip.AddrPortFrom(n.Local, bind))
	if e != nil {
		return nil, e
	}
	return &privatePackets{datagrams, target, receive}, nil
}

type privatePackets struct {
	net.PacketConn
	peer     netip.AddrPort
	receiver bool
}

func (p *privatePackets) approved(peer net.Addr) bool {
	if peer == nil {
		return false
	}
	endpoint, e := netip.ParseAddrPort(peer.String())
	return e == nil && endpoint.Port() != 0 && endpoint.Addr() == p.peer.Addr() && (p.receiver || endpoint == p.peer)
}
func (p *privatePackets) WriteTo(b []byte, peer net.Addr) (int, error) {
	if !p.approved(peer) {
		return 0, errors.New("WireGuard 测速目的未授权")
	}
	return p.PacketConn.WriteTo(b, peer)
}
func (p *privatePackets) ReadFrom(b []byte) (int, net.Addr, error) {
	for {
		size, peer, err := p.PacketConn.ReadFrom(b)
		if err != nil || p.approved(peer) {
			return size, peer, err
		}
	}
}
