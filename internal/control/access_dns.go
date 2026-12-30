package control

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/access"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const accessIndex = "access/names-v1"
const accessPrefix = "access/record-v1/"
const accessInterval = time.Minute

// A Node receives the subset referenced by its actual assignment, never the
// entire catalog. The projection is cached until either input changes.
type accessDelivery struct {
	names     string
	value     *spec.AccessDNS
	digest    string
	confirmed bool
	last      int64
}

type accessState struct {
	resolver access.Resolver
	wake     chan struct{}
	reload   atomic.Bool
	// All fields below are protected by Server.mu.
	epoch      uint64
	records    access.Cache
	force      map[string]bool
	running    map[string]bool
	deliveries map[string]*accessDelivery
}

func (a *accessState) notify() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// Change the inventory in the same transaction as the catalog. Removing the
// last reference forgets both families. A deleted and re-added domain cannot
// inherit stale results or an in-flight lookup from its previous lifetime.
func syncAccessNames(tx *sql.Tx, groups []spec.AccessGroup) error {
	var previous []string
	if err := persist.Load(tx, accessIndex, &previous); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	names := access.Domains(groups)
	if slices.Equal(names, previous) {
		return nil
	}
	for _, name := range previous {
		if _, ok := slices.BinarySearch(names, name); ok {
			continue
		}
		if _, err := tx.Exec("DELETE FROM kv WHERE k=?", accessPrefix+name); err != nil {
			return err
		}
	}
	persist.Notify(tx, "access", "inventory")
	return persist.Save(tx, accessIndex, names)
}

func (a *accessState) load(db persist.DB) error {
	if a.records != nil && !a.reload.Load() {
		return nil
	}
	// One controller writer. Notifications are delivered only after commit.
	a.reload.Store(false)
	var names []string
	if e := persist.Load(db, accessIndex, &names); e != nil && !errors.Is(e, sql.ErrNoRows) {
		a.reload.Store(true)
		return e
	}
	records := access.Cache{}
	for _, name := range names {
		var record access.Record
		if e := persist.Load(db, accessPrefix+name, &record); e != nil && !errors.Is(e, sql.ErrNoRows) {
			a.reload.Store(true)
			return e
		}
		records[name] = record
	}
	a.epoch++
	a.records = records
	a.force = map[string]bool{}
	a.running = map[string]bool{}
	a.deliveries = map[string]*accessDelivery{}
	return nil
}

func (s *Server) accessExchange(tx *sql.Tx, id string, a spec.Assignment, r spec.Report, reply *spec.Reply) error {
	if reply.Target != nil {
		a = *reply.Target
	}
	capable := slices.Contains(r.Status.Drivers, spec.AccessFeature)
	if !capable {
		if len(a.AccessGroups) > 0 {
			return problem(409, "节点需升级后才能使用访问规则组")
		}
		return nil
	}
	reply.Features = append(reply.Features, spec.AccessFeature)
	names := a.AccessNames
	if names == "" && len(a.AccessGroups) > 0 {
		names = strings.Join(access.Domains(a.AccessGroups), ",")
	}
	v := &s.access
	if names == "" {
		delete(v.deliveries, id)
		return nil
	}
	if err := v.load(tx); err != nil {
		return err
	}
	item := v.deliveries[id]
	if item == nil || item.names != names || item.value.Generation != a.Generation {
		data := v.records.For(strings.Split(names, ","), a.Generation)
		item = &accessDelivery{names: names, value: data, digest: access.Digest(data)}
		v.deliveries[id] = item
	}
	item.last = time.Now().Unix()
	item.confirmed = reply.Target == nil && r.AccessDigest == item.digest && r.Applied == a.Generation
	if !item.confirmed {
		reply.AccessDNS = item.value
	}
	return nil
}

func (s *Server) accessBatch(ctx context.Context, now time.Time) bool {
	s.handoff.gate.RLock()
	if s.handoff.stopped || s.updates.draining {
		s.handoff.gate.RUnlock()
		return false
	}
	s.mu.Lock()
	v := &s.access
	if v.load(s.db) != nil {
		s.mu.Unlock()
		s.handoff.gate.RUnlock()
		return false
	}
	epoch, resolver := v.epoch, v.resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	var due []string
	for name, item := range v.records {
		if !v.running[name] && (v.force[name] || item.Checked == 0 || item.Checked > now.Unix() || now.Unix()-item.Checked >= int64(accessInterval/time.Second)) {
			due = append(due, name)
		}
	}
	slices.SortFunc(due, func(x, y string) int {
		if v.force[x] != v.force[y] {
			if v.force[x] {
				return -1
			}
			return 1
		}
		if v.records[x].Checked < v.records[y].Checked {
			return -1
		}
		if v.records[x].Checked > v.records[y].Checked {
			return 1
		}
		return strings.Compare(x, y)
	})
	names := due[:min(8, len(due))]
	prev := make([]access.Record, len(names))
	for i, name := range names {
		prev[i] = v.records[name]
		v.running[name] = true
		delete(v.force, name)
	}
	s.mu.Unlock()
	s.handoff.gate.RUnlock()
	if len(names) == 0 {
		return false
	}

	// Neither the database writer nor the handoff gate is held during DNS.
	queries, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	fresh := make([]access.Record, len(names))
	for i, name := range names {
		wg.Go(func() { fresh[i] = prev[i].Refresh(queries, resolver, name, now) })
	}
	wg.Wait()
	s.handoff.gate.RLock()
	defer s.handoff.gate.RUnlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if v.epoch != epoch || v.reload.Load() {
		return false
	}
	for _, name := range names {
		delete(v.running, name)
	}
	if ctx.Err() != nil || s.handoff.stopped || s.updates.draining {
		return false
	}
	err := s.db.Update(func(tx *sql.Tx) error {
		for i, name := range names {
			if err := persist.Save(tx, accessPrefix+name, fresh[i]); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return false
	}
	for i, name := range names {
		v.records[name] = fresh[i]
	}
	for node, d := range v.deliveries {
		if d.last < now.Add(-15*time.Minute).Unix() {
			delete(v.deliveries, node)
			continue
		}
		changed := false
		for i, name := range names {
			if _, ok := d.value.Answers[name]; !ok {
				continue
			}
			x, y := prev[i], fresh[i]
			if !slices.Equal(x.IPv4.IPs, y.IPv4.IPs) || !slices.Equal(x.IPv6.IPs, y.IPv6.IPs) || x.IPv4.Absent != y.IPv4.Absent || x.IPv6.Absent != y.IPv6.Absent {
				changed = true
				break
			}
		}
		if changed {
			d.value = v.records.For(strings.Split(d.names, ","), d.value.Generation)
			d.digest = access.Digest(d.value)
			d.confirmed = false
			s.wakeNode(node)
		}
	}
	return len(due) > len(names)
}

func runAccess(ctx context.Context, s *Server) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		for ctx.Err() == nil && s.accessBatch(ctx, time.Now().UTC()) {
		}
		select {
		case <-ctx.Done():
			return
		case <-s.access.wake:
		case <-ticker.C:
		}
	}
}

// A report can race the final commit. Caller must hold Server.mu.
func (a *accessState) status() map[string]any {
	nodes := map[string]any{}
	for id, d := range a.deliveries {
		nodes[id] = map[string]any{"names": strings.Split(d.names, ","), "confirmed": d.confirmed, "seen": d.last}
	}
	pending := maps.Clone(a.running)
	maps.Copy(pending, a.force)
	return map[string]any{"dns": maps.Clone(a.records), "nodes": nodes, "pending": pending, "interval": int(accessInterval / time.Second)}
}
