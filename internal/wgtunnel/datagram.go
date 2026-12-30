package wgtunnel

import (
	"errors"
	"net"
	"net/netip"
)

// Datagram is bound exclusively inside the user-space stack. Verify the
// adjacent peer on each packet, independently of the listener's source ACL.
type Datagram struct {
	socket  net.PacketConn
	network *Network
	port    uint16
}

func (n *Network) ListenUDP(port uint16) (*Datagram, error) {
	if !n.CanListen(port) {
		return nil, errors.New("专网 UDP 端口未授权")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return nil, net.ErrClosed
	}
	c, e := n.stack.ListenUDPAddrPort(netip.AddrPortFrom(n.Local, port))
	if e != nil {
		return nil, e
	}
	return &Datagram{c, n, port}, nil
}
func (d *Datagram) Close() error        { return d.socket.Close() }
func (d *Datagram) LocalAddr() net.Addr { return d.socket.LocalAddr() }
func (d *Datagram) ReadFromUDPAddrPort(b []byte) (int, netip.AddrPort, error) {
	for {
		n, peer, e := d.socket.ReadFrom(b)
		if e != nil {
			return n, netip.AddrPort{}, e
		}
		a, ok := peer.(*net.UDPAddr)
		if !ok {
			continue
		}
		remote := a.AddrPort()
		remote = netip.AddrPortFrom(remote.Addr().Unmap(), remote.Port())
		if d.network.CanAccept(remote.Addr(), d.port) && !d.network.CanAcceptGOST(remote.Addr(), d.port) {
			return n, remote, nil
		}
	}
}
func (d *Datagram) WriteToUDPAddrPort(b []byte, to netip.AddrPort) (int, error) {
	if !d.network.CanAccept(to.Addr(), d.port) || d.network.CanAcceptGOST(to.Addr(), d.port) {
		return 0, errors.New("专网对端未授权")
	}
	return d.socket.WriteTo(b, net.UDPAddrFromAddrPort(to))
}
