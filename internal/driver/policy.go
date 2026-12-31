package driver

import (
	"context"
	"errors"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/time/rate"
)

// Each direction has one controller for all listeners. Metering is optional;
// dynamic limits measure application writes independently of exported stats.
type adaptive struct {
	nic    *nicController
	cfg    spec.DynamicLimit
	start  time.Time
	bytes  atomic.Uint64
	active atomic.Pointer[rate.Limiter]
}

func (d *adaptive) tick(now time.Time) {
	if d == nil {
		return
	}
	active := d.active.Load() != nil
	window := d.cfg.TriggerSeconds
	if active {
		window = d.cfg.ReleaseSeconds
	}
	if elapsed := now.Sub(d.start); elapsed >= time.Duration(window)*time.Second {
		avg := float64(d.bytes.Swap(0)) / 125000 / elapsed.Seconds()
		d.start = now
		if !active && avg >= float64(d.cfg.TriggerMbps) {
			d.active.Store(bucket(d.cfg.LimitMbps))
		}
		if active && avg <= float64(d.cfg.ReleaseMbps) {
			d.active.Store(nil)
		}
	}
}
func (d *adaptive) cap() *rate.Limiter {
	if d == nil {
		return nil
	}
	return d.active.Load()
}

type admissions struct {
	mu              sync.Mutex
	maxConn, maxIPs int
	ips             map[netip.Addr]int
	live            map[*lease]struct{}
}
type lease struct {
	registry    *clientRegistry
	opened      time.Time
	transferred atomic.Uint64
	probe       atomic.Pointer[sourceProbe]
	activity    atomic.Uint32
	addr        netip.Addr
	cancel      context.CancelFunc
	local, node *admissions
}

func newAdmissions(conn, ips int) *admissions {
	return &admissions{maxConn: conn, maxIPs: ips, ips: map[netip.Addr]int{}, live: map[*lease]struct{}{}}
}
func (a *admissions) acquire(l *lease) bool {
	if a == nil {
		return true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if (a.maxConn > 0 && len(a.live) >= a.maxConn) || (a.maxIPs > 0 && a.ips[l.addr] == 0 && len(a.ips) >= a.maxIPs) {
		return false
	}
	a.live[l] = struct{}{}
	a.ips[l.addr]++
	return true
}
func (a *admissions) release(l *lease) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.live[l]; !ok {
		return
	}
	delete(a.live, l)
	a.ips[l.addr]--
	if a.ips[l.addr] == 0 {
		delete(a.ips, l.addr)
	}
}
func (a *admissions) counts() (int, int) {
	if a == nil {
		return 0, 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.live), len(a.ips)
}
func (a *admissions) interrupt() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for v := range a.live {
		v.cancel()
	}
}
func (l *lease) close() {
	if l == nil {
		return
	}
	l.cancel()
	l.registry.release(l)
	l.local.release(l)
	l.node.release(l)
}

type nodePolicy struct {
	cfg      *spec.NodeLimits
	up, down *adaptive
	clients  *admissions
}

func newNodePolicy(cfg *spec.NodeLimits) *nodePolicy {
	p := &nodePolicy{cfg: cfg}
	if cfg == nil {
		return p
	}
	if cfg.UsesNIC() {
		// Either forwarding direction can transmit over the selected NIC.
		// Charge them both against a single budget, once per payload write.
		p.up = &adaptive{nic: newNICController(*cfg.Dynamic)}
		p.down = p.up
	} else if d := cfg.Dynamic; d != nil {
		now := time.Now()
		p.up, p.down = &adaptive{cfg: *d, start: now}, &adaptive{cfg: *d, start: now}
	}
	if cfg.MaxConnections > 0 || cfg.MaxIPs > 0 {
		p.clients = newAdmissions(cfg.MaxConnections, cfg.MaxIPs)
	}
	return p
}

func (w *worker) admit(addr netip.Addr) (context.Context, *lease, bool) {
	parent, open := w.admissionContext()
	if !open || w.flow.up.account.paused() {
		return nil, nil, false
	}
	g := w.flow.up.guard
	if g == nil && w.flow.clients == nil && w.flow.up.account == nil {
		return parent, nil, true
	}
	ctx, cancel := context.WithCancel(parent)
	l := &lease{addr: addr.Unmap(), cancel: cancel, node: w.flow.clients}
	if g != nil {
		for _, w := range g.wallets {
			if w.reason(time.Now(), true) != "" {
				l.close()
				return nil, nil, false
			}
		}
		l.local = g.active
	}
	if !l.node.acquire(l) || !l.local.acquire(l) || (g != nil && g.state(time.Now()).Paused != "") || !w.flow.up.account.admit(l) {
		l.close()
		return nil, nil, false
	}
	return ctx, l, true
}

// Called by the monitor under Manager.mu. A stopped quota must also retire
// existing idle connections and must not close another listener's sessions.
func (m *Manager) checkLimits(now time.Time) {
	if p := m.nodePolicy; p != nil {
		if p.cfg.UsesNIC() {
			p.up.nic.tick(now, m.readInterface)
		} else {
			p.up.tick(now)
			p.down.tick(now)
		}
	}
	m.clients.refresh(now)
	for id, h := range m.accountLimits.holds {
		if !now.Before(h.until) {
			delete(m.accountLimits.holds, id)
		}
	}
	for _, w := range m.running {
		if a := w.flow.up.account; a != nil {
			m.sampleProduct(w.cfg.ID, w.cfg.ServiceID, a.product, now)
		}
		g := w.flow.up.guard
		paused := g != nil && g.state(now).Paused != ""
		if paused {
			g.active.interrupt()
		}
		if paused != w.paused {
			w.paused = paused
			m.notifyStatus()
		}
	}
}
func (m *Manager) flushLedgers() error {
	if len(m.ledgers) == 0 {
		return nil
	}
	var result error
	active := make(map[*ledger]bool)
	for _, w := range m.running {
		if g := w.flow.up.guard; g != nil && g.book != nil {
			active[g.book] = true
		}
	}
	for id, b := range m.ledgers {
		if e := b.checkpoint(); e != nil {
			if result == nil {
				result = e
			}
			continue
		}
		if !active[b] {
			delete(m.ledgers, id)
		}
	}
	return result
}
func (m *Manager) LimitReport() *spec.LimitReport {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.nodePolicy
	if p == nil {
		return nil
	}
	r := &spec.LimitReport{UploadLimited: p.up.cap() != nil, DownloadLimited: p.down.cap() != nil}
	if p.cfg.UsesNIC() {
		snapshot := p.up.nic.report
		r.NIC = &snapshot
		r.UploadLimited = snapshot.CapMbps < p.cfg.Dynamic.TriggerMbps
		r.DownloadLimited = r.UploadLimited
	}
	r.Connections, r.IPs = p.clients.counts()
	if p.cfg.Filtering() {
		h := &m.slots.protocols
		r.ReplyDenied = h.replies.Load()
		r.HTTPDenied, r.SOCKSDenied, r.TLSDenied, r.Unclassified = h.http.Load(), h.socks.Load(), h.tls.Load(), h.unknown.Load()
	}
	now := time.Now()
	for _, w := range m.running {
		g := w.flow.up.guard
		if g == nil {
			continue
		}
		entry := g.usage(now, true)
		entry.ServiceID = w.cfg.ServiceID
		if a := w.flow.up.account; a != nil {
			if b := a.product.cap(); b != nil {
				entry.ProductLimited = true
				entry.ProductBPS = uint64(b.Limit())
			}
		}
		if entry.Paused == "storage" {
			r.Error = "额度持久化失败，相关入口已暂停，请检查节点存储。"
		}
		r.Entries = append(r.Entries, entry)
	}
	if len(r.Entries) == 0 && p.cfg == nil {
		return nil
	}
	slices.SortFunc(r.Entries, func(a, b spec.LimitUsage) int { return strings.Compare(a.ServiceID, b.ServiceID) })
	return r
}

func prepareLimits(c *config) error {
	if len(c.Shared) > 0 {
		if c.Role != "entry" || c.ServiceID == "" || !c.Meter || len(c.Shared) > spec.MaxSharedBindings || c.Driver == "iptables" || c.Driver == "nftables" {
			return errSharedJournal
		}
		c.Shared = slices.Clone(c.Shared)
		for i, b := range c.Shared {
			c.Shared[i].Policy.Bonus = b.Policy.Bonus.Clone()
			if !sharedID.MatchString(b.ID) || b.Policy.Validate(false) != nil ||
				slices.ContainsFunc(c.Shared[:i], func(v spec.SharedBinding) bool { return v.ID == b.ID }) ||
				b.Policy.MeterCredit() && (i != len(c.Shared)-1 || c.Driver == "external") ||
				i == 2 && !b.Policy.MeterCredit() {
				return errSharedJournal
			}
		}
	}
	if c.Limits != nil {
		if c.Role != "entry" || c.ServiceID == "" {
			return errors.New("service limits require an entry and service ID")
		}
		if c.Limits.TriggerMbps > 0 && !c.Meter {
			return errors.New("动态商品需要入口计量")
		}
		if err := c.Limits.Validate(); err != nil {
			return err
		}
		l := *c.Limits
		l.Bonus = l.Bonus.Clone()
		c.Limits = &l
	}
	if c.NodeLimits != nil {
		if err := c.NodeLimits.Validate(); err != nil {
			return err
		}
		c.NodeLimits = c.NodeLimits.Clone()
	}
	if (c.Driver == "nftables" || c.Driver == "iptables") && (c.NodeLimits != nil || c.Limits != nil) {
		return errors.New(c.Driver + " does not support admission or dynamic policies")
	}
	return nil
}
func (m *Manager) nextPolicy(next map[string]*config) *nodePolicy {
	var cfg *spec.NodeLimits
	for _, c := range next {
		cfg = c.NodeLimits
		break
	}
	if p := m.nodePolicy; p != nil && reflect.DeepEqual(cfg, p.cfg) {
		return p
	}
	p := newNodePolicy(cfg)
	if cfg.UsesNIC() {
		p.up.nic.tick(time.Now(), m.readInterface)
	}
	return p
}
