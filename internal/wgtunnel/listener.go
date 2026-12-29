package wgtunnel

import (
	"errors"
	"net"
	"net/netip"
)

// gVisor cannot rebind a just-closed listener while previous relay streams
// still own the port. Keep the inner socket for the life of the profile and
// lease it exclusively to one worker revision. With no active worker, close
// incoming connections immediately. No stream is queued across revisions.
type relayPort struct {
	socket net.Listener
	active *relayListener
}

type relayListener struct {
	network *Network
	port    *relayPort
	conns   chan net.Conn
	done    chan struct{}
}

func (l *relayListener) Addr() net.Addr { return l.port.socket.Addr() }

func (l *relayListener) Accept() (net.Conn, error) {
	select {
	case <-l.done:
		return nil, net.ErrClosed
	case c := <-l.conns:
		return c, nil
	}
}

func (l *relayListener) Close() error {
	l.network.mu.Lock()
	defer l.network.mu.Unlock()
	if l.port.active == l {
		l.port.detach()
	}
	return nil
}

// Called with the network lock held. Old leases cannot close a replacement.
func (p *relayPort) detach() {
	if p.active != nil {
		close(p.active.done)
		p.active = nil
	}
}

func (n *Network) ListenTCP(port uint16) (net.Listener, error) {
	if !n.CanListen(port) {
		return nil, errors.New("WireGuard 私网端口未授权")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return nil, net.ErrClosed
	}
	if n.ports == nil {
		n.ports = make(map[uint16]*relayPort)
	}
	p := n.ports[port]
	if p == nil {
		socket, err := n.stack.ListenTCPAddrPort(netip.AddrPortFrom(n.Local, port))
		if err != nil {
			return nil, err
		}
		p = &relayPort{socket: socket}
		n.ports[port] = p
		n.listeners.Go(func() { n.servePort(port, p) })
	}
	if p.active != nil {
		return nil, errors.New("WireGuard 私网端口已在使用")
	}
	p.active = &relayListener{network: n, port: p, conns: make(chan net.Conn), done: make(chan struct{})}
	return p.active, nil
}

func (n *Network) servePort(port uint16, p *relayPort) {
	for {
		conn, err := p.socket.Accept()
		n.mu.Lock()
		if err != nil {
			p.detach()
			delete(n.ports, port)
			n.mu.Unlock()
			p.socket.Close()
			return
		}
		l := p.active
		n.mu.Unlock()
		remote, parseErr := netip.ParseAddrPort(conn.RemoteAddr().String())
		if l == nil || parseErr != nil || !n.CanAccept(remote.Addr(), port) {
			conn.Close()
			continue
		}
		select {
		case <-l.done:
			conn.Close()
		case l.conns <- conn:
		}
	}
}

func (n *Network) close() {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return
	}
	n.closed = true
	for _, p := range n.ports {
		p.detach()
		p.socket.Close()
	}
	n.mu.Unlock()
	n.listeners.Wait()
	n.device.Close()
}
