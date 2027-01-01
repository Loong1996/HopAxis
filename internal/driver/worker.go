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

	"golang.org/x/time/rate"
)

// Bound Node-wide resource use independently of the number of listeners.
type slots struct {
	recorder     atomic.Pointer[connectionSink]
	focus        flowFocus
	offline      offlineGuard
	entries      entryBlocks
	protocols    protocolCounts
	sources      sourceMeter
	dispatch     dispatchMask
	reverse      reverseHub
	tcp, udp     chan struct{}
	targetChecks chan struct{}
	targetRate   *rate.Limiter
	queued       atomic.Int64
	opened       atomic.Uint64
	changed      chan struct{}
}

func newSlots() *slots {
	return &slots{targetRate: rate.NewLimiter(64, 32), targetChecks: make(chan struct{}, 16), changed: make(chan struct{}, 1), tcp: make(chan struct{}, 32768), udp: make(chan struct{}, 4096)}
}

type worker struct {
	tcpStats, udpStats flowStats
	nativeDownUntil    atomic.Int64
	born               int64
	paths              []*routeProcess
	reverseState       atomic.Uint32
	paused             bool // only the monitor accesses this field
	ingress            ingressSessions
	private            net.Listener
	exits              *exitSet
	cursor             targetCursor
	targets            targetHealth
	cfg                *config
	policy             atomic.Pointer[config]
	flow               flow
	slots              *slots
	ctx                context.Context
	cancel             context.CancelFunc
	wg                 sync.WaitGroup
	publicTCP          *net.TCPListener
	publicUDP          datagramListener
	tcp                *net.TCPListener
	udp                datagramListener
	child              *child
	udpChild           *child
	fault              atomic.Pointer[error]
	sessionsMu         sync.Mutex
	sessions           map[netip.AddrPort]*udpSession
}

func start(ctx context.Context, c *config, f flow, s *slots) (*worker, error) {
	w := &worker{cfg: c, flow: f, slots: s, born: time.Now().UnixMilli()}
	w.policy.Store(c)
	w.exits = newExitSet(c)
	if w.exits != nil {
		w.exits.dispatch = &s.dispatch
	}
	w.ctx, w.cancel = context.WithCancel(context.Background())
	if c.wire != nil && c.exit() {
		conn, e := c.wire.ListenTCP(c.address.Port())
		if e != nil {
			w.close()
			return nil, e
		}
		w.private = conn
		return w, nil
	}
	if c.Strategy == "reverse-exit" {
		if c.ReverseFXP() {
			p, e := launch(ctx, c, s)
			if e != nil {
				w.close()
				return nil, e
			}
			w.child = p
		}
		return w, nil
	}
	family := "4"
	if c.address.Addr().Is6() {
		family = "6"
	}
	var err error
	privateFXP := c.PrivateFXP() && c.Role == "transit"
	if privateFXP {
		if err := w.listenFXPPrivate(); err != nil {
			w.close()
			return nil, err
		}
	}
	if !privateFXP && c.tcp() {
		if c.Transport != nil && c.Transport.FastOpen {
			w.tcp, err = fastListen(ctx, "tcp"+family, c.address.String())
		} else {
			w.tcp, err = net.ListenTCP("tcp"+family, net.TCPAddrFromAddrPort(c.address))
		}
		if err != nil {
			w.close()
			return nil, err
		}
	}
	if !privateFXP && c.udp() {
		socket, e := net.ListenUDP("udp"+family, net.UDPAddrFromAddrPort(c.address))
		err = e
		if err != nil {
			w.close()
			return nil, err
		}
		if c.Driver != "nftables" && c.Driver != "iptables" {
			tuneUDPReceive(socket)
		}
		w.udp = socket
		w.sessions = map[netip.AddrPort]*udpSession{}
	}
	if c.managedNAT() {
		if err := w.bindNetfilterGate(ctx); err != nil {
			w.close()
			return nil, err
		}
	}
	if c.routedChild() {
		err = w.prepareBranches(ctx)
		if err != nil {
			w.close()
			return nil, err
		}
	} else if c.binary != "" {
		if c.Driver == "socat" && c.Protocol == "both" {
			tcp, udp := *c, *c
			tcp.Protocol, udp.Protocol = "tcp", "udp"
			w.child, err = launch(ctx, &tcp, s)
			if err == nil {
				w.udpChild, err = launch(ctx, &udp, s)
			}
		} else {
			w.child, err = launch(ctx, c, s)
		}
		if err != nil {
			w.close()
			return nil, err
		}
	}
	return w, nil
}

func (w *worker) serve() {
	if w.cfg.Role == "transit" && w.cfg.Native != nil && w.cfg.Native.ProbeSeconds > 0 {
		w.wg.Go(w.observeNativeDestination)
	}
	if v := w.policy.Load(); v.Targets != nil && v.Targets.ProbeSeconds > 0 {
		w.targets.changed = make(chan struct{}, 1)
		w.wg.Go(w.observeTargets)
	}
	for _, p := range w.paths {
		w.wg.Go(func() { w.watchBranch(p) })
	}
	if w.private != nil {
		w.wg.Go(w.acceptPrivate)
		if !w.cfg.PrivateFXP() {
			return
		}
	}
	if w.cfg.Strategy == "reverse-exit" {
		if w.child != nil {
			w.wg.Go(func() { <-w.child.done; w.serveError(errors.New("reverse FXP process exited")) })
		}
		w.wg.Go(w.reconnect)
		return
	}
	// For NAT the sockets serve only to reserve the DNAT address.
	if w.cfg.Driver == "nftables" || w.cfg.Driver == "iptables" {
		return
	}
	for _, p := range []*child{w.child, w.udpChild} {
		if p == nil {
			continue
		}
		w.wg.Go(func() { <-p.done; w.serveError(fmt.Errorf("%s process exited", w.cfg.Driver)) })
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
	w.cfg.closeRelaySessions()
	if w.private != nil {
		w.private.Close()
	}
	if w.publicTCP != nil {
		_ = w.publicTCP.Close()
	}
	if w.publicUDP != nil {
		_ = w.publicUDP.Close()
	}
	if w.tcp != nil {
		_ = w.tcp.Close()
	}
	if w.udp != nil {
		_ = w.udp.Close()
	}
	if w.child != nil {
		w.child.stop()
	}
	if w.udpChild != nil {
		w.udpChild.stop()
	}
	w.wg.Wait()
	w.closeBranches()
}

func (w *worker) health() error {
	if err := w.fault.Load(); err != nil {
		return *err
	}
	if w.child != nil && !w.child.alive() || w.udpChild != nil && !w.udpChild.alive() {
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
		peer := conn.RemoteAddr().(*net.TCPAddr).AddrPort().Addr()
		if w.ctx.Err() != nil || !w.policy.Load().trustedPeer(peer) {
			if w.ctx.Err() == nil {
				w.reject(peer, "tcp")
				w.rejectObserved("tcp", conn.RemoteAddr().(*net.TCPAddr).AddrPort(), conn.LocalAddr(), "denied")
			}
			conn.Close()
			continue
		}
		select {
		case w.slots.tcp <- struct{}{}:
			w.slots.opened.Add(1)
			w.wg.Go(func() { w.forwardClient(conn) })
		default:
			w.tcpStats.failure("capacity")
			w.rejectObserved("tcp", conn.RemoteAddr().(*net.TCPAddr).AddrPort(), conn.LocalAddr(), "capacity")
			conn.Close()
		}
	}
}

const dialTimeout = 10 * time.Second

func (w *worker) dial(network, target string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(w.ctx, dialTimeout)
	defer cancel()
	return w.dialContext(ctx, network, target, netip.Addr{})
}

func (w *worker) dialContext(ctx context.Context, network, target string, source netip.Addr) (net.Conn, error) {
	if len(w.paths) > 0 {
		return w.dialPath(ctx, network, source)
	}
	if policy := w.policy.Load(); policy != nil && policy.SelfTargets != nil {
		addr, err := resolveSelfFamily(ctx, selfDNS, policy.SelfTargets, target, policy.targetAccess, policy.TargetFamily, policy.selfPeers)
		if err != nil {
			return nil, err
		}
		target = addr
	}
	// Native private targets and the next hop of a fixed private relay
	// can only be reached via the local userspace stack. A GOST entry
	// selects an authenticated relay below, including on retries.
	if w.cfg.wire != nil && w.cfg.FXP == nil && (w.cfg.Tunnel == nil || w.cfg.RelayHop) {
		return w.cfg.wire.DialContext(ctx, network, target)
	}
	dialer := net.Dialer{Timeout: dialTimeout}
	child := w.child
	if network == "udp" && w.udpChild != nil {
		child = w.udpChild
	}
	if child != nil {
		if !child.alive() {
			return nil, errors.New("forwarder unavailable")
		}
		target = child.address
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
	if w.cfg.nativeEdge != nil {
		return w.dialNative(ctx, &dialer, network, source)
	}
	if w.exits != nil {
		return w.exits.dial(ctx, &dialer, network, target, source)
	}
	if w.cfg.Strategy == "reverse" && child == nil {
		return w.dialReverse(ctx, network, target)
	}
	if child == nil && w.cfg.Tunnel != nil && !w.cfg.exit() && w.cfg.Strategy != "reverse-exit" {
		return w.cfg.dialRelay(ctx, &dialer, network, target)
	}
	if child == nil {
		network = familyNetwork(network, w.cfg.TargetFamily)
	}
	return dialer.DialContext(ctx, network, target)
}
