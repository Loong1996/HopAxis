// Package driver owns one Node's listeners. It never runs in a controller.
package driver

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/access"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/wgtunnel"
)

type Options struct {
	ManagementHost string
	ReadInterface  func(string) (uint64, uint64, error)
	EnableIPTables bool
	LimitDB        *sql.DB
	DataDir        string
	RealmPath      string
	GOSTPath       string
	EnableNFT      bool
}

type Manager struct {
	nodeSettings   spec.NodeSettings
	flowCursor     int
	flowNext       time.Time
	selfPeers      managementPeers
	managementHost string
	kernels        kernelManager
	accountLimits  accountLimitSet
	clients        clientRegistry
	readInterface  func(string) (uint64, uint64, error)
	wire           wgtunnel.Networks
	managedWG      map[string]wgtunnel.Profile
	gostWGGrants   map[string]string
	mu             sync.Mutex
	limitDB        *sql.DB
	quotaReady     bool
	ledgers        map[string]*ledger
	wallets        map[string]*sharedWallet
	nodePolicy     *nodePolicy
	binaries       map[string]string
	remote         linkedNAT
	nft            *natTable
	ipt            *iptTable
	desired        map[string]*config
	running        map[string]*worker
	limits         ceilings
	counters       map[string]*counter
	retired        []*counter
	slots          *slots
	stop           context.CancelFunc
	done           chan struct{}
	closed         bool
	fault          error
}

type counter struct {
	id, service, role, epoch string
	rx, tx                   atomic.Uint64
	expires                  time.Time
	ipBytes                  bool
	incompleteDay            string
}

func New(opt Options) (*Manager, error) {
	m := &Manager{
		managementHost: opt.ManagementHost,
		readInterface:  opt.ReadInterface,
		limitDB:        opt.LimitDB,
		ledgers:        map[string]*ledger{},
		desired:        map[string]*config{},
		running:        map[string]*worker{},
		counters:       map[string]*counter{},
		slots:          newSlots(),
		done:           make(chan struct{}),
	}
	m.initKernels(opt)
	// Only reclaim previously owned tables. A fresh node (even as root)
	// must not open either backend or install probe rules on startup.
	if err := m.recoverNAT(opt); err != nil {
		return nil, err
	}
	wire, e := wgtunnel.Load(os.Getenv("HOPAXIS_WG_FILE"))
	if e != nil {
		return nil, e
	}
	if err := m.restoreWallets(); err != nil {
		wire.Close()
		return nil, err
	}
	m.wire = wire
	m.gostWGGrants = wire.GOSTWGGrants()
	ctx, cancel := context.WithCancel(context.Background())
	m.stop = cancel
	go m.monitor(ctx)
	return m, nil
}

func (m *Manager) GOSTWGGrants() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return maps.Clone(m.gostWGGrants)
}

func (m *Manager) Capabilities() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := []string{spec.VendorExitFeature, spec.NativeExitFeature, spec.StageFeature, spec.TargetProbeFeature, spec.AddressFamilyFeature, spec.AccessFeature, spec.SelfTargetFeature, "native", "gost-relay", "limits-v1", "transport-v1", "exit-policy-v1", spec.ExitSelectionFeature, "targets-v1", "gost-chain-v1", "gost-chain-v2", "gost-carrier-v1", "dispatch-v1", spec.AccountLimitFeature, spec.AccountSessionFeature, spec.FilterFeature, spec.ResponseFilterFeature, spec.EntryGateFeature}
	if m.limitDB != nil {
		result = append(result, spec.SharedFeature, spec.BonusFeature)
	}
	if m.readInterface != nil {
		result = append(result, spec.NICLimitFeature)
	}
	if m.binaries[spec.SocatUDPFeature] != "" {
		result = append(result, spec.SocatUDPFeature)
	}
	if m.binaries["nginx"] != "" && streamAllowed() {
		result = append(result, spec.StreamFeature)
	}
	if m.binaries["fxp-v2udp"] != "" && fxpStreamAvailable() {
		result = append(result, "fxp-v2-stream-v1", spec.FXPRouteFeature, spec.FXPReverseFeature)
	}
	if fxpKnownBuild() && (m.binaries["fxp-v1"] != "" || m.binaries["fxp-v3"] != "") {
		result = append(result, spec.FXPMultiFeature)
	}
	if fxpKnownBuild() && m.binaries["fxp-v3"] != "" {
		result = append(result, spec.FXPOptionsFeature)
	}
	if m.binaries["fxp-v3"] != "" && fxpV3PlaintextAvailable() {
		result = append(result, spec.FXPV3HTTPFeature, spec.FXPV3WSFeature)
	}
	if m.profilesAvailable() {
		result = append(result, "external")
	}
	if len(m.wire) > 0 {
		result = append(result, "wireguard-v1", "wireguard-mesh-v1", spec.ReverseWGFeature, spec.FXPWGFeature)
	}
	if len(m.gostWGGrants) > 0 {
		result = append(result, spec.GOSTWireGuardFeature)
	}
	if hasTFO() {
		result = append(result, "fastopen")
	}
	for _, name := range []string{"realm", "gost", "nginx", "socat", "fxp-v1", "fxp-v2udp", "fxp-v3"} {
		if m.binaries[name] != "" {
			result = append(result, name)
		}
	}
	if m.natReady("nftables") {
		result = append(result, "nftables", "nftables-managed")
		if m.nft == nil || m.nft.meterSupported {
			result = append(result, "nft-meter-v1")
		}
	}
	if m.natReady("iptables") {
		result = append(result, "iptables", "iptables-managed")
		if m.ipt == nil || m.ipt.meterSupported {
			result = append(result, "ipt-meter-v1")
		}
	}
	return result
}

func (m *Manager) monitor(ctx context.Context) {
	defer close(m.done)
	tick := time.NewTicker(time.Second)
	var n uint64
	var unhealthy bool
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			m.mu.Lock()
			n++
			if !m.closed {
				m.checkLimits(time.Now())
				if n%5 == 0 {
					_ = m.flushLedgers()
				}
			}
			// A successful sample may clear a transient kernel read error
			// before the next tick. Reconcile a retained fault as well.
			if !m.closed && n%2 == 0 && (m.fault != nil || m.health() != nil) {
				retry, cancel := context.WithTimeout(ctx, 20*time.Second)
				m.fault = m.replace(retry, m.desired)
				cancel()
			}
			if unhealthy != (m.fault != nil) {
				unhealthy = m.fault != nil
				m.notifyStatus()
			}
			m.mu.Unlock()
		}
	}
}

func (m *Manager) Health() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return errors.Join(m.fault, m.health())
}

func (m *Manager) health() error {
	if m.closed {
		return errors.New("driver closed")
	}
	for id := range m.desired {
		if w := m.running[id]; w == nil {
			return fmt.Errorf("listener %s missing", id)
		} else if err := w.health(); err != nil {
			return fmt.Errorf("listener %s: %w", id, err)
		}
	}
	if m.remote.active {
		err := m.remote.link.Health()
		if errors.Is(err, ErrFirewallDisconnected) && m.remote.permit != nil {
			// The host removes rules on disconnect. Re-establish only the
			// authenticated set whose listeners are still held by this node.
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			err = m.syncFirewall(ctx, m.desired, m.counters)
		}
		return errors.Join(m.remote.err, err)
	}
	if m.ipt != nil {
		if e := m.ipt.health(); e != nil {
			return e
		}
	}
	if m.nft != nil {
		return m.nft.health()
	}
	return nil
}

// Apply replaces a complete local revision. Immutable, healthy listeners keep
// both their sockets and their active sessions. A failed revision is rolled
// back under a fresh deadline, even if the controller request was canceled.
func (m *Manager) Apply(ctx context.Context, listeners []spec.Listener) error {
	return m.ApplyAccess(ctx, listeners, nil)
}

// ApplyAccess binds the prepared, immutable policy table to this revision.
// Previous workers retain their own table if staging needs to be undone.
func (m *Manager) ApplyAccess(ctx context.Context, listeners []spec.Listener, groups *access.Runtime) error {
	if len(listeners) > 0 && listeners[0].NodeLimits.UsesNIC() && m.readInterface == nil {
		return errors.New("Node 不支持网卡反馈限速")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("driver closed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	next := make(map[string]*config, len(listeners))
	byPort := make(map[int][]*config)
	for _, s := range listeners {
		c, err := m.prepareAccess(s, groups)
		if err != nil {
			return fmt.Errorf("listener %q: %w", s.ID, err)
		}
		c.auditRevision, _ = ctx.Value(auditRevisionKey{}).(int64)
		if next[c.ID] != nil {
			return fmt.Errorf("duplicate listener %s", c.ID)
		}
		if c.Port > 0 {
			if c.udp() {
				for _, network := range m.wire {
					if c.Port == int(network.ListenPort) {
						return fmt.Errorf("UDP 端口 %d 已由 WireGuard 承载保留", c.Port)
					}
				}
			}
			for _, prev := range byPort[c.Port] {
				if c.conflicts(prev) {
					return fmt.Errorf("listeners %s and %s overlap on port %d", prev.ID, c.ID, c.Port)
				}
			}
			byPort[c.Port] = append(byPort[c.Port], c)
		}
		first := listeners[0]
		if first.NodeID != c.NodeID || !reflect.DeepEqual(first.NodeLimits, c.NodeLimits) || first.NodeUpMbps != c.NodeUpMbps || first.NodeDownMbps != c.NodeDownMbps {
			return errors.New("listeners disagree on Node identity or bandwidth limits")
		}
		next[c.ID] = c
	}
	for _, c := range next {
		if c.Stream != nil && (m.desired[c.ID] == nil || !m.desired[c.ID].canKeep(c)) {
			if err := streamPreflight(ctx, c); err != nil {
				return err
			}
			for _, option := range c.additional {
				if err := streamPreflight(ctx, option); err != nil {
					return err
				}
			}
		}
		if c.Strategy == "reverse" {
			server := next[c.Tunnel.RelayID]
			if server == nil || server.WireGuard != c.WireGuard || server.Strategy != "reverse-accept" || server.Tunnel.Protocol != c.Tunnel.Protocol || server.Tunnel.Password != c.Tunnel.Password || server.Tunnel.Targets[0] != c.Target {
				return errors.New("missing or mismatched reverse carrier")
			}
		}
	}
	if err := m.replace(ctx, next); err != nil {
		// On failure the old desired set remains authoritative. Ensure a
		// physical rollback failure is visible and retried by the monitor.
		if health := m.health(); health != nil {
			m.fault = health
		}
		return err
	}
	m.fault = nil
	m.desired = next
	return nil
}

func bandwidth(set map[string]*config) (int, int) {
	for _, c := range set {
		return c.NodeUpMbps, c.NodeDownMbps
	}
	return 0, 0
}

func (m *Manager) replace(ctx context.Context, next map[string]*config) error {
	if e := validateSelectedListeners(next, m.nodeSettings); e != nil {
		return e
	}
	policy := m.nextPolicy(next)
	limits := m.limits
	oldUp, oldDown := bandwidth(m.desired)
	up, down := bandwidth(next)
	if up != oldUp || down != oldDown {
		limits = makeCeilings(up, down)
	}

	kept := map[string]*worker{}
	removed := map[string]*worker{}
	occupied := map[int][]*worker{}
	for id, w := range m.running {
		if c := next[id]; c != nil && w.policy.Load().canKeep(c) && w.health() == nil {
			if c.managedNAT() && c != w.cfg {
				c.servicePorts = w.cfg.servicePorts
			}
			kept[id] = w
		} else {
			removed[id] = w
			occupied[w.cfg.Port] = append(occupied[w.cfg.Port], w)
		}
	}
	// Bind free ports first. Only release existing listeners when their
	// socket is actually needed by a replacement.
	stage := map[string]*worker{}
	stopped := map[string]*worker{}
	counters := map[string]*counter{}
	rollback := func(cause error) error {
		for _, w := range stage {
			w.close()
		}
		restore, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		for id, old := range stopped {
			w, err := start(restore, old.policy.Load(), old.flow, m.slots)
			if err != nil {
				delete(m.running, id)
				cause = errors.Join(cause, fmt.Errorf("rollback listener %s: %w", id, err))
				continue
			}
			m.running[id] = w
			w.serve()
		}
		return cause
	}

	var free, shared []*config
	for _, id := range slices.Sorted(maps.Keys(next)) {
		c := next[id]
		if c.Meter {
			counters[id] = m.counterFor(c)
		}
		if c.Native.HasVendor() {
			for _, choice := range append([]*config{c}, c.additional...) {
				if choice.nativeEdge.Mapping == "" {
					continue
				}
				key := spec.VendorMeterPrefix + choice.nativeEdge.NodeID
				if counters[key] == nil {
					counters[key] = m.counterFor(&config{Listener: spec.Listener{ID: key, Role: "transit"}})
				}
				choice.vendorMeter = counters[key]
			}
		}
		if kept[id] != nil {
			continue
		}
		overlaps := false
		for _, old := range occupied[c.Port] {
			if old.cfg.conflicts(c) {
				overlaps = true
				break
			}
		}
		if overlaps {
			shared = append(shared, c)
		} else {
			free = append(free, c)
		}
	}
	for _, c := range append(free, shared...) {
		if err := ctx.Err(); err != nil {
			return rollback(err)
		}
		for _, old := range occupied[c.Port] {
			id := old.cfg.ID
			if stopped[id] == nil && old.cfg.conflicts(c) {
				old.close()
				stopped[id] = old
			}
		}
		f := newFlow(limits, c.UpMbps, c.DownMbps, counters[c.ID])
		f.up.dynamic = policy.up
		f.down.dynamic = policy.down
		if c.Role == "entry" {
			f.up.offline, f.down.offline = &m.slots.offline, &m.slots.offline
			m.attachAccountLimit(&f, c)
			f.clients = policy.clients
			g, e := m.guardFor(c)
			if e != nil {
				return rollback(e)
			}
			f.up.guard, f.down.guard = g, g
		}
		w, err := start(ctx, c, f, m.slots)
		if err != nil {
			return rollback(fmt.Errorf("start listener %s: %w", c.ID, err))
		}
		stage[c.ID] = w
	}
	if err := ctx.Err(); err != nil {
		return rollback(err)
	}
	if err := m.syncFirewall(ctx, next, counters); err != nil {
		return rollback(err)
	}
	if m.nft != nil {
		if err := m.nft.replace(ctx, next, counters); err != nil {
			return rollback(err)
		}
	}
	if m.ipt != nil {
		if e := m.ipt.replace(ctx, next, counters); e != nil {
			if m.nft != nil {
				e = errors.Join(e, m.nft.replace(context.Background(), m.desired, m.counters))
			}
			return rollback(e)
		}
	}
	for id, old := range removed {
		if stopped[id] == nil {
			old.close()
		}
	}
	m.activateWallets(next)
	for id, w := range kept {
		prev := w.policy.Swap(next[id])
		if w.targets.changed != nil && !reflect.DeepEqual(prev.Targets, next[id].Targets) {
			select {
			case w.targets.changed <- struct{}{}:
			default:
			}
		}
	}
	for id, w := range stage {
		w.serve()
		kept[id] = w
	}
	m.running = kept
	m.limits = limits
	m.nodePolicy = policy
	m.commitCounters(counters)
	return nil
}

func (m *Manager) counterFor(c *config) *counter {
	ipBytes := c.Driver == "nftables" || c.Driver == "iptables"
	if prev := m.counters[c.ID]; prev != nil && prev.service == c.ServiceID && prev.role == c.Role && prev.ipBytes == ipBytes {
		return prev
	}
	return &counter{id: c.ID, service: c.ServiceID, role: c.Role, epoch: rand.Text(), ipBytes: ipBytes}
}

func (m *Manager) commitCounters(next map[string]*counter) {
	now := time.Now()
	for id, c := range m.counters {
		if next[id] != c {
			c.expires = now.Add(2 * time.Minute)
			m.retired = append(m.retired, c)
		}
	}
	m.counters = next
	m.expire(now)
}

func (m *Manager) expire(now time.Time) {
	for len(m.retired) > 4096 || len(m.retired) > 0 && !now.Before(m.retired[0].expires) {
		m.retired[0] = nil
		m.retired = m.retired[1:]
	}
}

// Stats returns cumulative bytes per listener instance. Kernel NAT counts IP
// bytes including headers, other drivers count payload. A change of unit starts
// a new epoch.
// Removed instances remain readable briefly so an in-flight final sample can
// be persisted. Consumers must key deltas by (ID, Epoch), not port number.
func (m *Manager) Stats() []spec.Counter {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	m.expire(now)
	day := now.UTC().Format(time.DateOnly)
	if !m.closed {
		m.sampleFirewall()
	}
	if m.nft != nil && !m.closed {
		m.nft.sampleErr = m.nft.sample(m.nft.meters)
	}
	if m.ipt != nil && !m.closed {
		m.ipt.sampleErr = m.ipt.sample(m.ipt.meter)
	}
	result := make([]spec.Counter, 0, len(m.counters)+len(m.retired))
	add := func(c *counter) {
		result = append(result, spec.Counter{ID: c.id, Epoch: c.epoch, RX: c.rx.Load(), TX: c.tx.Load(), Role: c.role, ServiceID: c.service, Incomplete: c.incompleteDay == day})
	}
	for _, c := range m.retired {
		add(c)
	}
	for _, id := range slices.Sorted(maps.Keys(m.counters)) {
		add(m.counters[id])
	}
	return result
}

// Close drains all workers and waits for child processes to exit.
func (m *Manager) Close() error {
	m.FocusFlows(nil)
	m.stop()
	m.mu.Lock()
	var err error
	if !m.closed {
		m.closed = true
		if m.slots.offline.timer != nil {
			m.slots.offline.timer.Stop()
		}
		for id, w := range m.running {
			w.close()
			delete(m.running, id)
		}
		if m.nft != nil {
			err = m.nft.close()
		}
		if m.ipt != nil {
			err = errors.Join(err, m.ipt.close())
		}
	}
	m.wire.Close()
	err = errors.Join(err, m.flushLedgers())
	for _, w := range m.wallets {
		w.mu.Lock()
		err = errors.Join(err, w.checkpoint())
		w.mu.Unlock()
	}
	m.mu.Unlock()
	<-m.done
	return err
}
