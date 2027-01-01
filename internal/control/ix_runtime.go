package control

import (
	"context"
	"database/sql"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/access"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// All except signal, the epoch and immutable DNS jobs are owned by Server.mu.
// The idle path has no DNS traffic or SQL polling when there are no domain hops.
type ixRuntime struct {
	resolver access.Resolver
	drafts   int
	wake     chan struct{}
	epoch    atomic.Uint64
	indexed  uint64
	links    map[string]*ixState
	busy     map[string]*ixFlight
	byNode   map[string][]*ixState
	contacts map[string]ixContact
	manualAt time.Time
}
type ixState struct {
	// A fixed egress does not participate in background discovery. An explicit
	// check may keep a short-lived proof here, never an automatic ACL record.
	proofOnlyUntil          time.Time
	edge                    planner.IXLink
	want, saved             ixRecord
	issue                   string
	dnsFailed               bool
	lanes                   [2]ixLane
	triggerAt, manualAt     time.Time
	probeAt, dnsAt, retryAt time.Time
}

func (x *ixRuntime) signal(reset bool) {
	if reset {
		x.epoch.Add(1)
	}
	select {
	case x.wake <- struct{}{}:
	default:
	}
}

func init() { register(module{Run: runIX}) }

func runIX(ctx context.Context, s *Server) {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	s.ix.signal(true)
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.ix.wake:
		case <-tick.C:
		}
		if ctx.Err() != nil {
			return
		}
		work := s.ixSchedule(time.Now().UTC())
		if len(work.domains) > 0 {
			s.ixResolve(ctx, work)
		}
	}
}

func (s *Server) ixIndex() error {
	x := &s.ix
	epoch := x.epoch.Load()
	cur, err := read[struct{ Catalog spec.Catalog }](s.db, "SELECT body FROM versions ORDER BY revision DESC LIMIT 1")
	if err != nil {
		return err
	}
	edges := planner.AutomaticIX(cur.Catalog)
	b, err := ixLoad(s.db)
	if err != nil {
		return err
	}
	next := map[string]*ixState{}
	byNode := map[string][]*ixState{}
	contacts := map[string]ixContact{}
	keys, err := ixKeys(s.db, b)
	if err != nil {
		return err
	}
	for key, e := range edges {
		r := b[key]
		r.From, r.To = e.From, e.To
		if !ixBound(s.db, r, keys) {
			r.clearPeer()
		}
		item := &ixState{edge: e, want: r, saved: r}
		if old := x.links[key]; old != nil && old.edge == e {
			item.dnsAt, item.dnsFailed = old.dnsAt, old.dnsFailed
			item.lanes, item.triggerAt, item.manualAt = old.lanes, old.triggerAt, old.manualAt
			if old.issue != "probing" {
				item.probeAt, item.issue = old.probeAt, old.issue
			}
			if (old.want.same(r) || !old.want.same(old.saved) && old.saved.same(r)) && ixBound(s.db, old.want, keys) {
				item.want = old.want
			}
			if old.saved.FromKey != "" && (old.saved.FromKey != r.FromKey || old.saved.ToKey != r.ToKey) {
				item.resetChecks()
			}
		}
		if len(r.sources()) == 0 {
			item.dnsAt = time.Time{}
		}
		next[key] = item
		for _, id := range []string{e.From, e.To} {
			byNode[id] = append(byNode[id], item)
			contacts[id] = x.contacts[id]
		}
	}
	for id, flight := range x.busy {
		if flight.measurement != nil && id == flight.link.edge.From {
			flight.measurement <- false
		}
		s.wakeNode(id)
	}
	x.byNode, x.contacts = byNode, contacts
	x.links, x.busy, x.indexed = next, map[string]*ixFlight{}, epoch
	return nil
}

type ixDNSWork struct {
	epoch    uint64
	resolver access.Resolver
	domains  []string
}

// Work only from a committed catalog. A preview, customer target, or API
// diagnostic cannot request an outbound connection.
func (s *Server) ixSchedule(now time.Time) ixDNSWork {
	var work ixDNSWork
	s.handoff.gate.RLock()
	defer s.handoff.gate.RUnlock()
	if s.handoff.stopped || s.updates.draining {
		return work
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	x := &s.ix
	if x.links == nil || x.indexed != x.epoch.Load() {
		if err := s.ixIndex(); err != nil {
			return work
		}
	}
	if len(x.links) == 0 {
		return work
	}
	for _, f := range x.busy {
		if !now.Before(f.receive.Expires) {
			s.finishIX(f, false, now)
		}
	}
	var due []*ixState
	domains := map[string]bool{}
	for key, v := range x.links {
		if !v.proofOnlyUntil.IsZero() {
			if !now.Before(v.proofOnlyUntil) {
				delete(x.links, key)
			}
			continue
		}
		v.want.expire(now, v.edge.Protocol)
		if !ixNumber(v.edge.Domain) && !now.Before(v.dnsAt) && (len(domains) < 8 || domains[v.edge.Domain]) {
			domains[v.edge.Domain] = true
			v.dnsAt = now.Add(time.Minute)
		}
		if !now.Before(v.retryAt) && !v.want.same(v.saved) || !now.Before(v.probeAt) && x.busy[v.edge.From] == nil && x.busy[v.edge.To] == nil {
			due = append(due, v)
		}
	}
	work = ixDNSWork{x.indexed, x.resolver, slices.Sorted(maps.Keys(domains))}
	if len(due) == 0 {
		return work
	}
	d, err := active(s.db)
	if err != nil || d.Job.ID != "" {
		if err == nil && d.Job.Actor == ixActor && d.expired(now) {
			_ = s.db.Update(expireDeployment)
		}
		return work
	}
	// Oldest requests first even when hundreds of entries share one IX.
	slices.SortFunc(due, func(a, b *ixState) int {
		if t := a.probeAt.Compare(b.probeAt); t != 0 {
			return t
		}
		return strings.Compare(a.edge.Key, b.edge.Key)
	})
	// Batch all changes to a shared receiver into one ordinary deployment.
	// A slow or offline IX must not consume another receiver's retry budget.
	groups := map[string]ixBook{}
	for _, v := range due {
		if now.Before(v.retryAt) || v.want.same(v.saved) {
			continue
		}
		id := v.edge.To
		if groups[id] == nil {
			groups[id] = ixBook{}
		}
		groups[id][v.edge.Key] = v.want
	}
	for i, id := range slices.Sorted(maps.Keys(groups)) {
		if i >= 8 {
			x.signal(false)
			return work
		}
		batch := groups[id]
		var pending bool
		err = s.db.Update(func(tx *sql.Tx) error {
			if e := applyIX(tx, id, batch); e != nil {
				return e
			}
			job, e := active(tx)
			pending = job.Job.ID != ""
			return e
		})
		for k, r := range batch {
			v := x.links[k]
			v.retryAt = now.Add(15 * time.Second)
			if err != nil {
				v.issue = "blocked"
				continue
			}
			if !pending {
				v.saved = r
				v.retryAt = time.Time{}
				if v.issue == "blocked" {
					v.issue = ""
				}
			}
		}
		if pending {
			return work
		}
	}
	if len(x.busy) >= 16 {
		return work
	}
	if !slices.ContainsFunc(due, func(v *ixState) bool {
		return !now.Before(v.probeAt) && x.busy[v.edge.From] == nil && x.busy[v.edge.To] == nil
	}) {
		return work
	}
	cur, err := current(s.db)
	if err != nil {
		return work
	}
	// A single status projection bounds SQL work for large groups and
	// old nodes which have no probing capability.
	var hosts map[string]spec.NodeStatus
	if len(due) > 4 {
		rows, err := stateNodes(s.db, cur.Catalog.Nodes)
		if err != nil {
			return work
		}
		hosts = map[string]spec.NodeStatus{}
		for _, st := range rows {
			hosts[st.ID] = st
		}
	}
	lookup := func(id string) (spec.NodeStatus, error) {
		if hosts != nil {
			return hosts[id], nil
		}
		return status(s.db, id)
	}
	for _, v := range due {
		if len(x.busy) >= 16 {
			break
		}
		e := v.edge
		if now.Before(v.probeAt) || x.busy[e.From] != nil || x.busy[e.To] != nil {
			continue
		}
		v.probeAt = now.Add(15 * time.Second)
		a, ea := lookup(e.From)
		b, eb := lookup(e.To)
		if ea != nil || eb != nil || !a.Online || !b.Online || a.Diverged || b.Diverged || a.Error != "" || b.Error != "" {
			v.issue = "offline"
			continue
		}
		if !s.startIX(cur, v, a, b, now) && v.issue != "no_port" {
			v.probeAt = now.Add(time.Minute)
		}
	}
	return work
}

func (s *Server) ixResolve(ctx context.Context, work ixDNSWork) {
	now := time.Now().UTC()
	results := work.lookup(ctx, now)
	s.handoff.gate.RLock()
	defer s.handoff.gate.RUnlock()
	if ctx.Err() != nil || s.handoff.stopped || s.updates.draining {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	x := &s.ix
	if work.epoch != x.epoch.Load() {
		return
	}
	for _, v := range x.links {
		if !v.proofOnlyUntil.IsZero() {
			continue
		}
		i, ok := slices.BinarySearch(work.domains, v.edge.Domain)
		if !ok {
			continue
		}
		family := results[i].IPv4
		if strings.Contains(v.edge.Bind, ":") {
			family = results[i].IPv6
		}
		v.dnsFailed = !v.rememberDNS(family, now)
	}
	x.signal(false)
}

// All A or AAAA addresses for this family's hop are allowed. Empty, overflow,
// invalid and partial-family failures retain the last complete good set.
func (v *ixState) rememberDNS(f access.Family, now time.Time) bool {
	if f.Error != "" || f.Absent || len(f.IPs) == 0 || len(f.IPs) > access.MaxFamily {
		return false
	}
	for _, raw := range f.IPs {
		a, err := netip.ParseAddr(raw)
		if err != nil || !validIXAddress(a, v.edge) {
			return false
		}
	}
	v.want.DNS, v.want.DNSAt = slices.Clone(f.IPs), now.Unix()
	v.retryAt = time.Time{}
	return true
}
