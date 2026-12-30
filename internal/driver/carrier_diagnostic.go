package driver

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/wgtunnel"
)

// Workers live in an isolated slot set. Their plan is rebuilt from the
// locally signed-off branch, never from a public API listener payload.
// The ordinary Manager's ports, counters, sessions and limits are untouched.
type CarrierDiagnostic struct {
	workers  []*worker
	wire     *wgtunnel.Network
	peer     netip.Addr
	port     uint16
	receiver bool
}

func withoutSecrets(list []spec.Listener) []spec.Listener {
	out := slices.Clone(list)
	clean := func(t spec.Tunnel) spec.Tunnel {
		t.Username, t.Password, t.CA, t.Cert, t.Key, t.ServerName = "", "", "", "", "", ""
		return t
	}
	for i := range out {
		l := &out[i]
		if l.Tunnel != nil {
			t := clean(*l.Tunnel)
			l.Tunnel = &t
		}
		l.RelayChain = slices.Clone(l.RelayChain)
		for j, t := range l.RelayChain {
			l.RelayChain[j] = clean(t)
		}
		if l.FXP != nil {
			t := *l.FXP
			t.Key = ""
			l.FXP = &t
		}
		if l.Stream != nil {
			t := *l.Stream
			t.Material = nil
			l.Stream = &t
		}
	}
	return out
}
func (m *Manager) StartCarrier(ctx context.Context, node string, p spec.CarrierPath, cmd spec.CarrierCommand) (*CarrierDiagnostic, error) {
	index := p.Index(node)
	if p.Validate() != nil || index < 0 || cmd.Path != p.Digest() || cmd.ID == "" || !time.Now().Before(cmd.Expires) ||
		p.Protocol != "both" && p.Protocol != cmd.Protocol {
		return nil, spec.ErrCarrierPermit
	}
	if _, _, err := cmd.Budget(); err != nil {
		return nil, err
	}
	d := &CarrierDiagnostic{receiver: index == len(p.Nodes)-1}
	if p.Driver == "native" {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.closed || len(cmd.Listeners) != 0 || p.WireGuard == "" || m.managedWG[p.WireGuard].ManagedVersion != cmd.WGVersion {
			return nil, spec.ErrCarrierPermit
		}
		wire := m.wire[p.WireGuard]
		if wire == nil || wire.Local.String() != p.Nodes[index].Address {
			return nil, spec.ErrCarrierPermit
		}
		d.wire = wire
		d.peer = netip.MustParseAddr(p.Nodes[1-index].Address)
		d.port = uint16(p.Nodes[1].Port)
		endpoint := netip.AddrPortFrom(d.peer, d.port).String()
		if d.receiver {
			if !wire.CanAccept(d.peer, d.port) || wire.CanAcceptGOST(d.peer, d.port) {
				return nil, spec.ErrCarrierPermit
			}
		} else if !wire.CanDialPeer(endpoint) || wire.CanDialGOST(endpoint) {
			return nil, spec.ErrCarrierPermit
		}
		return d, nil
	}
	plan, e := planner.CarrierPlan(p, cmd.ID, cmd.Protocol, cmd.WGVersion)
	if e != nil {
		return nil, e
	}
	expected := planner.CarrierListeners(plan, node)
	base, _ := json.Marshal(expected)
	received, _ := json.Marshal(withoutSecrets(cmd.Listeners))
	if len(expected) == 0 || string(base) != string(received) {
		return nil, spec.ErrCarrierPermit
	}
	var configs []*config
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, net.ErrClosed
	}
	for _, l := range cmd.Listeners {
		c, e := m.prepare(l)
		if e != nil {
			m.mu.Unlock()
			return nil, e
		}
		for _, other := range m.desired {
			if other.ID == l.ID || other.Port == l.Port && l.Port != 0 || d.receiver && other.Port == p.Sink {
				m.mu.Unlock()
				return nil, errors.New("测速端口与业务监听冲突")
			}
		}
		configs = append(configs, c)
	}
	m.mu.Unlock()
	slots := newSlots()
	slots.tcp = make(chan struct{}, 12)
	slots.udp = make(chan struct{}, 12)
	for _, c := range configs {
		if c.Stream != nil {
			if e := streamPreflight(ctx, c); e != nil {
				d.Close()
				return nil, e
			}
		}
		w, e := start(ctx, c, newFlow(ceilings{}, 0, 0, nil), slots)
		if e != nil {
			d.Close()
			return nil, e
		}
		d.workers = append(d.workers, w)
	}
	for _, w := range d.workers {
		w.serve()
	}
	return d, nil
}
func (d *CarrierDiagnostic) Close() {
	if d == nil {
		return
	}
	for _, w := range d.workers {
		w.close()
	}
}
func (d *CarrierDiagnostic) Ready() bool {
	if d.wire != nil {
		return d.wire.AdapterReady()
	}
	if len(d.workers) == 0 {
		return false
	}
	for _, w := range d.workers {
		if w.health() != nil {
			return false
		}
		if w.cfg.Strategy == "reverse" && !w.slots.reverse.connected(w.cfg.Tunnel.RelayID) {
			return false
		}
		if w.cfg.Strategy == "reverse-exit" && w.reverseState.Load() != 4 {
			return false
		}
	}
	return true
}
func (d *CarrierDiagnostic) PrivateTCP(ctx context.Context) (net.Conn, error) {
	if d.receiver || d.wire == nil {
		return nil, spec.ErrCarrierPermit
	}
	return d.wire.DialContext(ctx, "tcp", netip.AddrPortFrom(d.peer, d.port).String())
}
func (d *CarrierDiagnostic) PrivateListen() (net.Listener, error) {
	if !d.receiver || d.wire == nil {
		return nil, spec.ErrCarrierPermit
	}
	return d.wire.ListenTCP(d.port)
}
func (d *CarrierDiagnostic) PrivateUDP() (net.PacketConn, error) {
	if d.wire == nil {
		return nil, spec.ErrCarrierPermit
	}
	return d.wire.DiagnosticPackets(d.peer, d.port, d.receiver)
}
