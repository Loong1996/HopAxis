package driver

import (
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"net/netip"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// The registry is local to one Manager. Connections are tracked from admission
// even before a new limit is configured, so a change cannot exempt old flows.
type clientRegistry struct {
	mu      sync.Mutex
	seq     uint64
	live    map[*lease]clientRecord
	byEntry map[string]*clientPool
}
type clientRecord struct {
	entry string
	seq   uint64
}
type clientPool struct {
	rule   spec.AccountLimit
	probes map[netip.Addr]*sourceProbe
	ips    map[netip.Addr]int
	active map[*lease]bool
}

func (p *clientPool) add(l *lease) bool {
	if p == nil {
		return true
	}
	r := p.rule
	if r.Expires > 0 && time.Now().Unix() >= r.Expires {
		return false
	}
	if r.Paused || r.MaxConnections > 0 && len(p.active) >= r.MaxConnections || r.MaxIPs > 0 && p.ips[l.addr] == 0 && len(p.ips) >= r.MaxIPs {
		return false
	}
	if p.probes != nil {
		probe := p.probes[l.addr]
		if probe == nil {
			// Bound the provisional set even without a configured session cap.
			if len(p.probes) >= 36864 {
				return false
			}
			probe = &sourceProbe{first: l.opened, threshold: r.ActiveBytes}
			p.probes[l.addr] = probe
		}
		probe.live++
		if probe.live == 1 {
			probe.first = l.opened
		}
		probe.bytes.Add(l.transferred.Load())
		l.probe.Store(probe)
		if p.ips[l.addr] > 0 || probe.ready(time.Now(), r) {
			p.ips[l.addr] = probe.live
			probe.promoted.Store(true)
		}
	} else {
		p.ips[l.addr]++
	}
	p.active[l] = true
	return true
}
func (g *accountGate) admit(l *lease) bool {
	if g == nil || g.sessions == nil {
		return true
	}
	registry := g.sessions
	registry.mu.Lock()
	defer registry.mu.Unlock()
	l.opened = time.Now()
	if !registry.byEntry[g.entry].add(l) {
		return false
	}
	if registry.live == nil {
		registry.live = make(map[*lease]clientRecord)
	}
	registry.seq++
	l.registry = registry
	registry.live[l] = clientRecord{entry: g.entry, seq: registry.seq}
	return true
}
func (r *clientRegistry) release(l *lease) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	x := r.live[l]
	delete(r.live, l)
	p := r.byEntry[x.entry]
	if p == nil || !p.active[l] {
		return
	}
	delete(p.active, l)
	if probe := p.probes[l.addr]; probe != nil {
		probe.live--
		if probe.live == 0 {
			probe.idle = time.Now()
			probe.promoted.Store(false)
		}
		l.probe.Store(nil)
		if p.ips[l.addr] == 0 {
			return
		}
	}
	p.ips[l.addr]--
	if p.ips[l.addr] == 0 {
		delete(p.ips, l.addr)
	}
}
func (r *clientRegistry) replace(rules []spec.AccountLimit) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byEntry = make(map[string]*clientPool)
	for _, rule := range rules {
		if rule.MaxIPs == 0 && rule.MaxConnections == 0 && !rule.Paused && rule.Expires == 0 {
			continue
		}
		p := &clientPool{rule: rule, active: map[*lease]bool{}, ips: map[netip.Addr]int{}}
		if rule.ActiveBytes > 0 || rule.ActiveSeconds > 0 {
			p.probes = map[netip.Addr]*sourceProbe{}
		}
		for _, entry := range rule.Entries {
			r.byEntry[entry] = p
		}
	}
	// On a reduction preserve established bidirectional sessions first, then
	// older sessions. A callback never waits on an I/O operation under this lock.
	type pair struct {
		l         *lease
		rec       clientRecord
		confirmed bool
	}
	live := make([]pair, 0, len(r.live))
	for l, rec := range r.live {
		l.probe.Store(nil)
		if r.byEntry[rec.entry] != nil {
			live = append(live, pair{l, rec, l.activity.Load() == 3})
		}
	}
	sort.Slice(live, func(i, j int) bool {
		if live[i].confirmed != live[j].confirmed {
			return live[i].confirmed
		}
		return live[i].rec.seq < live[j].rec.seq
	})
	for _, x := range live {
		if !r.byEntry[x.rec.entry].add(x.l) {
			delete(r.live, x.l)
			x.l.cancel()
		}
	}
}
func (r *clientRegistry) counts(entry string) (int, int, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.byEntry[entry]
	if p == nil {
		return 0, 0, 0
	}
	count := 0
	for l := range p.active {
		if l.activity.Load() == 3 {
			count++
		}
	}
	return len(p.ips), len(p.active), count
}
func (l *lease) payload(down bool, n int) {
	if l == nil || l.registry == nil || n <= 0 {
		return
	}
	l.transferred.Add(uint64(n))
	if probe := l.probe.Load(); probe != nil && !probe.promoted.Load() {
		probe.bytes.Add(uint64(n))
		if probe.threshold != 0 && probe.bytes.Load() >= probe.threshold {
			l.registry.refresh(time.Now())
		}
	}
	if l.activity.Load() == 3 {
		return
	}
	if down {
		l.activity.Or(2)
	} else {
		l.activity.Or(1)
	}
}

// Short-lived sources still consume a connection. Traffic from simultaneous
// leases on different rules contributes to the same IP observation.
type sourceProbe struct {
	first, idle time.Time
	live        int
	threshold   uint64
	bytes       atomic.Uint64
	promoted    atomic.Bool
}

func (q *sourceProbe) ready(now time.Time, r spec.AccountLimit) bool {
	return r.ActiveBytes > 0 && q.bytes.Load() >= r.ActiveBytes || r.ActiveSeconds > 0 && now.Sub(q.first) >= time.Duration(r.ActiveSeconds)*time.Second
}
func (r *clientRegistry) refresh(now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, p := range r.byEntry {
		if p.rule.Entries[0] != id {
			continue
		}
		expired := p.rule.Expires > 0 && now.Unix() >= p.rule.Expires
		if !expired && p.probes == nil {
			continue
		}
		// Choose older observations first when several qualify on one tick.
		var ready []netip.Addr
		for addr, q := range p.probes {
			if q.live == 0 {
				if now.Sub(q.idle) >= time.Minute {
					delete(p.probes, addr)
				}
			} else if !q.promoted.Load() && q.ready(now, p.rule) {
				ready = append(ready, addr)
			}
		}
		if len(ready) == 0 && !expired {
			continue
		}
		sort.Slice(ready, func(i, j int) bool {
			a, b := p.probes[ready[i]].first, p.probes[ready[j]].first
			if a.Equal(b) {
				return ready[i].Less(ready[j])
			}
			return a.Before(b)
		})
		for _, addr := range ready {
			if len(p.ips) >= p.rule.MaxIPs {
				break
			}
			q := p.probes[addr]
			q.promoted.Store(true)
			p.ips[addr] = q.live
		}
		if expired || len(p.ips) >= p.rule.MaxIPs {
			for l := range p.active {
				if expired || p.ips[l.addr] == 0 {
					l.cancel()
				}
			}
		}
	}
}
