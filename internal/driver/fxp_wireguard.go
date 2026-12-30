package driver

import (
	"errors"
	"net"
	"net/netip"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type datagramListener interface {
	ReadFromUDPAddrPort([]byte) (int, netip.AddrPort, error)
	WriteToUDPAddrPort([]byte, netip.AddrPort) (int, error)
	LocalAddr() net.Addr
	Close() error
}

func (c *config) validateFXPNetwork() error {
	n := c.wire
	peer := func(addr string) bool { return n.CanDialPeer(addr) && !n.CanDialGOST(addr) }
	invalid := errors.New("FXP 专网要求逐跳授权对端地址和端口，不得复用其他承载的专用许可")
	if c.Tunnel != nil || c.Stream != nil || c.RelayHop || c.Driver != "native" && (!spec.FXPDriver(c.Driver) || c.FXP == nil) {
		return invalid
	}
	if c.Role == "entry" {
		if c.FXP == nil || c.FXPRelayNext != "" || !peer(c.FXP.Endpoint) {
			return invalid
		}
		for _, v := range c.FXPAlternates {
			if !peer(v.Endpoint) {
				return invalid
			}
		}
		return nil
	}
	if c.Role != "transit" || c.Transport != nil || c.Strategy != "" || len(c.hosts) == 0 || len(c.hosts) != len(c.Allow) {
		return invalid
	}
	a := c.address.Addr()
	if a != n.Local && (!a.IsUnspecified() || a.BitLen() != n.Local.BitLen()) {
		return invalid
	}
	for source := range c.hosts {
		if !n.CanAccept(source, c.address.Port()) || n.CanAcceptGOST(source, c.address.Port()) {
			return invalid
		}
	}
	if c.FXPRelayNext != "" {
		if c.Driver != "native" || len(c.FXPRelayNext) != 24 || c.FXP != nil || !peer(c.Target) {
			return invalid
		}
	} else if c.FXP == nil {
		return invalid
	}
	return nil
}
func (w *worker) listenFXPPrivate() error {
	c := w.cfg
	var err error
	if c.tcp() {
		w.private, err = c.wire.ListenTCP(c.address.Port())
		if err != nil {
			return err
		}
	}
	if c.udp() {
		socket, e := c.wire.ListenUDP(c.address.Port())
		if e != nil {
			return e
		}
		w.udp = socket
		w.sessions = map[netip.AddrPort]*udpSession{}
	}
	return nil
}
