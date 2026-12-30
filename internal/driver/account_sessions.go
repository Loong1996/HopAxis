package driver

import (
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"net/netip"
	"sort"
	"sync"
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
	ips    map[netip.Addr]int
	active map[*lease]bool
}

func (p *clientPool) add(l *lease) bool {
	if p == nil {
		return true
	}
	r := p.rule
	if r.Paused || r.MaxConnections > 0 && len(p.active) >= r.MaxConnections || r.MaxIPs > 0 && p.ips[l.addr] == 0 && len(p.ips) >= r.MaxIPs {
		return false
	}
	p.ips[l.addr]++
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
		if rule.MaxIPs == 0 && rule.MaxConnections == 0 && !rule.Paused {
			continue
		}
		p := &clientPool{rule: rule, active: map[*lease]bool{}, ips: map[netip.Addr]int{}}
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
	if l == nil || l.registry == nil || n <= 0 || l.activity.Load() == 3 {
		return
	}
	if down {
		l.activity.Or(2)
	} else {
		l.activity.Or(1)
	}
}
