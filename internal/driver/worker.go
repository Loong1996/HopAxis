package driver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Bound Node-wide resource use independently of the number of listeners.
type slots struct {
	tcp, udp chan struct{}
	queued   atomic.Int64
}

func newSlots() *slots {
	return &slots{tcp: make(chan struct{}, 32768), udp: make(chan struct{}, 4096)}
}

type worker struct {
	cfg        *config
	policy     atomic.Pointer[config]
	flow       flow
	slots      *slots
	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup
	tcp        *net.TCPListener
	udp        *net.UDPConn
	child      *child
	fault      atomic.Pointer[error]
	sessionsMu sync.Mutex
	sessions   map[netip.AddrPort]*udpSession
}

func start(ctx context.Context, c *config, f flow, s *slots) (*worker, error) {
	w := &worker{cfg: c, flow: f, slots: s}
	w.policy.Store(c)
	w.ctx, w.cancel = context.WithCancel(context.Background())
	family := "4"
	if c.address.Addr().Is6() {
		family = "6"
	}
	var err error
	if c.tcp() {
		w.tcp, err = net.ListenTCP("tcp"+family, net.TCPAddrFromAddrPort(c.address))
		if err != nil {
			w.close()
			return nil, err
		}
	}
	if c.udp() {
		w.udp, err = net.ListenUDP("udp"+family, net.UDPAddrFromAddrPort(c.address))
		if err != nil {
			w.close()
			return nil, err
		}
		w.sessions = map[netip.AddrPort]*udpSession{}
	}
	if c.binary != "" {
		w.child, err = launch(ctx, c)
		if err != nil {
			w.close()
			return nil, err
		}
	}
	return w, nil
}

func (w *worker) serve() {
	// For NAT the sockets serve only to reserve the DNAT address.
	if w.cfg.Driver == "nftables" {
		return
	}
	if w.child != nil {
		w.wg.Go(func() {
			<-w.child.done
			w.serveError(fmt.Errorf("%s process exited", w.cfg.Driver))
		})
	}
	if w.tcp != nil {
		w.wg.Go(w.accept)
	}
	if w.udp != nil {
		w.wg.Go(w.receive)
	}
}

func (w *worker) close() {
	w.cancel()
	if w.tcp != nil {
		_ = w.tcp.Close()
	}
	if w.udp != nil {
		_ = w.udp.Close()
	}
	if w.child != nil {
		w.child.stop()
	}
	w.wg.Wait()
}

func (w *worker) health() error {
	if err := w.fault.Load(); err != nil {
		return *err
	}
	if w.child != nil && !w.child.alive() {
		return fmt.Errorf("%s process exited", w.cfg.Driver)
	}
	return w.ctx.Err()
}

func (w *worker) serveError(err error) {
	if w.ctx.Err() == nil {
		w.fault.CompareAndSwap(nil, &err)
		w.cancel()
	}
}

func (w *worker) accept() {
	for {
		conn, err := w.tcp.AcceptTCP()
		if err != nil {
			if errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE) {
				select {
				case <-time.After(100 * time.Millisecond):
					continue
				case <-w.ctx.Done():
					return
				}
			}
			w.serveError(err)
			return
		}
		if w.ctx.Err() != nil || !w.policy.Load().accepts(conn.RemoteAddr().(*net.TCPAddr).AddrPort().Addr()) {
			conn.Close()
			continue
		}
		select {
		case w.slots.tcp <- struct{}{}:
			w.wg.Go(func() {
				defer func() { <-w.slots.tcp }()
				defer conn.Close()
				stop := context.AfterFunc(w.ctx, func() { conn.Close() })
				defer stop()
				if w.cfg.exit() {
					w.serveRelay(conn)
					return
				}
				remote, err := w.dial("tcp", w.cfg.Target)
				if err != nil {
					return
				}
				defer remote.Close()
				pipeTCP(w.ctx, conn, remote, w.flow)
			})
		default:
			conn.Close()
		}
	}
}

const dialTimeout = 10 * time.Second

func (w *worker) dial(network, target string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(w.ctx, dialTimeout)
	defer cancel()
	dialer := net.Dialer{Timeout: dialTimeout}
	if w.child != nil {
		if !w.child.alive() {
			return nil, errors.New("forwarder unavailable")
		}
		target = w.child.address
	} else {
		// Check resolved addresses as well as literals. DNS can change
		// during a listener's lifetime.
		dialer.ControlContext = func(_ context.Context, _, address string, _ syscall.RawConn) error {
			peer, err := netip.ParseAddrPort(address)
			if err != nil {
				return err
			}
			if peer.Port() == w.cfg.address.Port() && w.cfg.localListener(peer.Addr()) {
				return errors.New("destination loops back to this listener")
			}
			return nil
		}
	}
	if w.cfg.Tunnel != nil && !w.cfg.exit() {
		return w.dialRelay(ctx, &dialer, network, target)
	}
	return dialer.DialContext(ctx, network, target)
}
