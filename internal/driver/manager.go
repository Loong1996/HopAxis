// Package driver owns one Node's listeners. It never runs in a controller.
package driver

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type Options struct {
	DataDir   string
	RealmPath string
	GOSTPath  string
	EnableNFT bool
}

type Manager struct {
	mu       sync.Mutex
	binaries map[string]string
	nft      *natTable
	desired  map[string]*config
	running  map[string]*worker
	limits   ceilings
	counters map[string]*counter
	retired  []*counter
	slots    *slots
	stop     context.CancelFunc
	done     chan struct{}
	closed   bool
	fault    error
}

type counter struct {
	id, service, role, epoch string
	rx, tx                   atomic.Uint64
	expires                  time.Time
}

func New(opt Options) (*Manager, error) {
	m := &Manager{
		binaries: detectBinaries(opt),
		desired:  map[string]*config{},
		running:  map[string]*worker{},
		counters: map[string]*counter{},
		slots:    newSlots(),
		done:     make(chan struct{}),
	}
	if opt.EnableNFT {
		nt, err := openNAT(opt.DataDir)
		if err != nil {
			return nil, err
		}
		m.nft = nt
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.stop = cancel
	go m.monitor(ctx)
	return m, nil
}

func (m *Manager) Capabilities() []string {
	result := []string{"native", "gost-relay"}
	for _, name := range []string{"realm", "gost"} {
		if m.binaries[name] != "" {
			result = append(result, name)
		}
	}
	if m.nft != nil {
		result = append(result, "nftables")
	}
	return result
}

func (m *Manager) monitor(ctx context.Context) {
	defer close(m.done)
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			m.mu.Lock()
			if !m.closed && m.health() != nil {
				retry, cancel := context.WithTimeout(ctx, 20*time.Second)
				m.fault = m.replace(retry, m.desired)
				cancel()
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
	if m.nft != nil {
		return m.nft.health()
	}
	return nil
}

// Apply replaces a complete local revision. Immutable, healthy listeners keep
// both their sockets and their active sessions. A failed revision is rolled
// back under a fresh deadline, even if the controller request was canceled.
func (m *Manager) Apply(ctx context.Context, listeners []spec.Listener) error {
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
		c, err := m.prepare(s)
		if err != nil {
			return fmt.Errorf("listener %q: %w", s.ID, err)
		}
		if next[c.ID] != nil {
			return fmt.Errorf("duplicate listener %s", c.ID)
		}
		for _, prev := range byPort[c.Port] {
			if c.conflicts(prev) {
				return fmt.Errorf("listeners %s and %s overlap on port %d", prev.ID, c.ID, c.Port)
			}
		}
		byPort[c.Port] = append(byPort[c.Port], c)
		first := listeners[0]
		if first.NodeID != c.NodeID || first.NodeUpMbps != c.NodeUpMbps || first.NodeDownMbps != c.NodeDownMbps {
			return errors.New("listeners disagree on Node identity or bandwidth limits")
		}
		next[c.ID] = c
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
		w, err := start(ctx, c, f, m.slots)
		if err != nil {
			return rollback(fmt.Errorf("start listener %s: %w", c.ID, err))
		}
		stage[c.ID] = w
	}
	if err := ctx.Err(); err != nil {
		return rollback(err)
	}
	if m.nft != nil {
		if err := m.nft.replace(ctx, next); err != nil {
			return rollback(err)
		}
	}
	for id, old := range removed {
		if stopped[id] == nil {
			old.close()
		}
	}
	for id, w := range kept {
		w.policy.Store(next[id])
	}
	for id, w := range stage {
		w.serve()
		kept[id] = w
	}
	m.running = kept
	m.limits = limits
	m.commitCounters(counters)
	return nil
}

func (m *Manager) counterFor(c *config) *counter {
	if prev := m.counters[c.ID]; prev != nil && prev.service == c.ServiceID && prev.role == c.Role {
		return prev
	}
	return &counter{id: c.ID, service: c.ServiceID, role: c.Role, epoch: rand.Text()}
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

// Stats returns cumulative payload bytes, separated by listener instance.
// Removed instances remain readable briefly so an in-flight final sample can
// be persisted. Consumers must key deltas by (ID, Epoch), not port number.
func (m *Manager) Stats() []spec.Counter {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expire(time.Now())
	result := make([]spec.Counter, 0, len(m.counters)+len(m.retired))
	add := func(c *counter) {
		result = append(result, spec.Counter{ID: c.id, Epoch: c.epoch, RX: c.rx.Load(), TX: c.tx.Load()})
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
	m.stop()
	m.mu.Lock()
	var err error
	if !m.closed {
		m.closed = true
		for id, w := range m.running {
			w.close()
			delete(m.running, id)
		}
		if m.nft != nil {
			err = m.nft.close()
		}
	}
	m.mu.Unlock()
	<-m.done
	return err
}
