package driver

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/time/rate"
)

// The timer is independent of management I/O. Only the atomic limit is
// read by the hot path. A nil limit means no loss of management contact.
type offlineGuard struct {
	active   atomic.Pointer[offlineLimit]
	policy   spec.OfflinePolicy
	deadline time.Time
	timer    *time.Timer
}

type offlineLimit struct{ speed *rate.Limiter }

func (g *offlineGuard) current() *offlineLimit {
	if g == nil {
		return nil
	}
	return g.active.Load()
}
func (g *offlineGuard) stopped() bool {
	p := g.current()
	return p != nil && p.speed == nil
}
func (g *offlineGuard) wait(ctx context.Context, n int) error {
	p := g.current()
	if p == nil {
		return nil
	}
	if p.speed == nil {
		return errors.New("管理失联，入口已暂停")
	}
	return p.speed.WaitN(ctx, n)
}
func (g *offlineGuard) packet(n int) bool {
	p := g.current()
	return p == nil || p.speed != nil && p.speed.AllowN(time.Now(), n)
}

func (m *Manager) OfflineRestricted() bool { return m.slots.offline.current() != nil }

// SetOfflinePolicy is called for an authenticated, non-divergent heartbeat,
// or with online=false before opening a persisted listener after a restart.
func (m *Manager) SetOfflinePolicy(p spec.OfflinePolicy, online bool) error {
	if err := p.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("driver closed")
	}
	g := &m.slots.offline
	if p.Restricted() && !g.policy.Restricted() {
		for _, c := range m.desired {
			if c.DirectNAT() {
				return errors.New("直通 NAT 无法执行失联保护，请使用托管转发")
			}
		}
	}
	g.policy = p
	if !p.Restricted() {
		if g.timer != nil {
			g.timer.Stop()
			g.timer = nil
		}
		g.deadline = time.Time{}
		g.active.Store(nil)
		return nil
	}
	if !online {
		if g.timer != nil {
			g.timer.Stop()
			g.timer = nil
		}
		g.deadline = time.Time{}
		m.restrictLocked()
		return nil
	}
	g.active.Store(nil)
	d := time.Duration(p.AfterSeconds) * time.Second
	g.deadline = time.Now().Add(d)
	if g.timer == nil {
		g.timer = time.AfterFunc(d, m.checkOffline)
	} else {
		g.timer.Reset(d)
	}
	return nil
}

func (m *Manager) checkOffline() {
	m.mu.Lock()
	defer m.mu.Unlock()
	g := &m.slots.offline
	if m.closed || !g.policy.Restricted() || g.timer == nil {
		return
	}
	if d := time.Until(g.deadline); d > 0 {
		g.timer.Reset(d)
		return
	}
	g.timer = nil
	m.restrictLocked()
}

func (m *Manager) restrictLocked() {
	g := &m.slots.offline
	g.active.Store(&offlineLimit{speed: bucket(g.policy.Mbps)})
	// Retire established entry sessions including kernel splice flows. New
	// connections are admitted through the restricted path. Transit is shared
	// infrastructure and is never stopped by this policy.
	for _, w := range m.running {
		if w.cfg.Role == "entry" {
			w.ingress.retire()
		}
	}
}
