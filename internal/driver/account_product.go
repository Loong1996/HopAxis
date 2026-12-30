package driver

import (
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/time/rate"
)

func (b *accountBucket) blocked(now time.Time) bool {
	return b != nil && (b.paused || b.expires > 0 && now.Unix() >= b.expires)
}

// Count completed application writes only. Manager.mu serializes windows,
// while existing TCP and UDP workers observe a changing bidirectional cap.
type productGate struct {
	cfg                 spec.ProductRate
	start, recoverAfter time.Time
	base                uint64
	up, down            *atomic.Uint64
	active              atomic.Pointer[accountBucket]
}

func (g *productGate) total() uint64 { return g.up.Load() + g.down.Load() }
func (g *productGate) cap() *rate.Limiter {
	if g == nil {
		return nil
	}
	if b := g.active.Load(); b != nil {
		return b.limit
	}
	return nil
}
func (g *productGate) packet(now time.Time, n int) bool {
	b := g.cap()
	return b == nil || b.AllowN(now, n)
}
func (g *productGate) tick(now time.Time) {
	if g == nil {
		return
	}
	p := g.cfg
	limited := g.cap() != nil
	window := p.TriggerSeconds
	if limited {
		window = p.ReleaseSeconds
	}
	elapsed := now.Sub(g.start)
	if elapsed < time.Duration(window)*time.Second {
		return
	}
	total := g.total()
	shares := max(1, p.RateShares)
	avg := float64(total-g.base) * float64(shares) / 125000 / elapsed.Seconds()
	g.base, g.start = total, now
	if limited {
		if !now.Before(g.recoverAfter) && avg <= float64(p.ReleaseMbps) {
			close(g.active.Swap(nil).changed)
		}
	} else if avg >= float64(p.TriggerMbps) {
		g.restrict(now)
		g.recoverAfter = now.Add(time.Duration(p.CooldownSeconds) * time.Second)
	}
}

func (g *productGate) restrict(now time.Time) {
	bps := int64(g.cfg.LimitMbps) * 125000 / int64(max(1, g.cfg.RateShares))
	initial := int(bps / 100)
	burst := max(maxDatagram, initial)
	b := rate.NewLimiter(rate.Limit(bps), burst)
	b.AllowN(now, burst-initial)
	g.active.Store(&accountBucket{limit: b, changed: make(chan struct{})})
}

// A quick stop/start cannot cancel the cooldown. The same service and
// listener must own the policy on both sides of the restart. Closed entries
// age out after a full quiet window and any remaining minimum cap duration.
type productHold struct {
	service             string
	cfg                 spec.ProductRate
	recoverAfter, until time.Time
}

func (m *Manager) sampleProduct(entry, service string, g *productGate, now time.Time) {
	if g == nil {
		return
	}
	g.tick(now)
	if g.cap() == nil {
		delete(m.accountLimits.holds, entry)
		return
	}
	until := now.Add(time.Duration(g.cfg.ReleaseSeconds) * time.Second)
	if until.Before(g.recoverAfter) {
		until = g.recoverAfter
	}
	if m.accountLimits.holds == nil {
		m.accountLimits.holds = map[string]productHold{}
	}
	m.accountLimits.holds[entry] = productHold{service: service, cfg: g.cfg, recoverAfter: g.recoverAfter, until: until}
}
