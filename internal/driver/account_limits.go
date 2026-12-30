package driver

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/time/rate"
)

var errAccountPaused = errors.New("account quota exhausted")

// Lanes are copied into existing TCP sessions. An indirection per metered
// entry keeps policy changes visible without rebinding or replacing workers.
type accountGate struct {
	active   atomic.Pointer[accountBucket]
	sessions *clientRegistry
	entry    string
	product  *productGate
}

type accountBucket struct {
	paused  bool
	expires int64
	limit   *rate.Limiter
	changed chan struct{}
}

type accountLimitSet struct {
	holds   map[string]productHold
	rules   []spec.AccountLimit
	entries map[string]*accountBucket
}

func (g *accountGate) paused() bool {
	if g == nil {
		return false
	}
	b := g.active.Load()
	return b != nil && b.blocked(time.Now())
}

func (g *accountGate) packet(now time.Time, n int) bool {
	if g == nil {
		return true
	}
	b := g.active.Load()
	return !b.blocked(now) && (b == nil || b.limit == nil || b.limit.AllowN(now, n)) && g.product.packet(now, n)
}

// A small slice of shared bandwidth can imply long waits. Cancel old
// reservations on policy changes, including a quota pause or recovery.
func (g *accountGate) wait(ctx context.Context, n int) error {
	if g == nil {
		return nil
	}
	if g.product != nil {
		if err := waitAccountBucket(ctx, n, &g.product.active); err != nil {
			return err
		}
	}
	return waitAccountBucket(ctx, n, &g.active)
}
func waitAccountBucket(ctx context.Context, n int, active *atomic.Pointer[accountBucket]) error {
	for {
		b := active.Load()
		if b == nil {
			return nil
		}
		if b.blocked(time.Now()) {
			return errAccountPaused
		}
		if b.limit == nil {
			return nil
		}
		now := time.Now()
		r := b.limit.ReserveN(now, n)
		if !r.OK() {
			return errors.New("account bandwidth reservation failed")
		}
		delay := r.DelayFrom(now)
		if delay <= 0 {
			return nil
		}
		t := time.NewTimer(delay)
		select {
		case <-t.C:
			return nil
		case <-ctx.Done():
			t.Stop()
			r.Cancel()
			return ctx.Err()
		case <-b.changed:
			t.Stop()
			r.Cancel()
		}
	}
}

func (m *Manager) attachAccountLimit(f *flow, c *config) {
	if !c.Meter && !strings.HasPrefix(c.ServiceID, "ss-") && !strings.HasPrefix(c.ServiceID, "cs-") || c.Driver == "nftables" || c.Driver == "iptables" {
		return
	}
	g := &accountGate{sessions: &m.clients, entry: c.ID}
	if c.Limits != nil && c.Limits.TriggerMbps > 0 {
		g.product = &productGate{cfg: c.Limits.ProductRate, start: time.Now(), up: f.up.count, down: f.down.count}
		g.product.base = g.product.total()
		if hold, ok := m.accountLimits.holds[c.ID]; ok && hold.service == c.ServiceID && g.product.start.Before(hold.until) {
			hold.cfg.RateShares = g.product.cfg.RateShares
			if hold.cfg == g.product.cfg {
				g.product.recoverAfter = hold.recoverAfter
				g.product.restrict(g.product.start)
			}
		}
		// Restarts and edits that keep the same listener and metering
		// epoch must not grant a new trigger window or cancel cooldown.
		if w := m.running[c.ID]; w != nil && w.flow.up.account != nil {
			prior := w.flow.up.account.product
			if prior != nil && prior.up == g.product.up && prior.down == g.product.down {
				old := prior.cfg
				old.RateShares = g.product.cfg.RateShares
				if prior.cfg == g.product.cfg {
					g.product = prior
				} else if old == g.product.cfg && prior.cap() != nil {
					// Changing the number of active siblings adjusts the share
					// without prematurely restoring the full rate.
					g.product.recoverAfter = prior.recoverAfter
					g.product.restrict(time.Now())
				}
			}
		}
	}
	g.active.Store(m.accountLimits.entries[c.ID])
	f.up.account, f.down.account = g, g
}

// SetAccountLimits installs a validated snapshot. Share one bucket across
// both directions and all entries for the same pool on this Node.
func (m *Manager) SetAccountLimits(rules []spec.AccountLimit) {
	m.mu.Lock()
	defer m.mu.Unlock()
	previous := m.accountLimits
	next := accountLimitSet{holds: previous.holds, rules: slices.Clone(rules), entries: map[string]*accountBucket{}}
	keep := map[*accountBucket]bool{}
	old := map[string]spec.AccountLimit{}
	for _, r := range previous.rules {
		old[r.Pool] = r
	}
	for i, r := range rules {
		next.rules[i].Entries = slices.Clone(r.Entries)
		var b *accountBucket
		if p, ok := old[r.Pool]; ok && p.Expires == r.Expires && p.Paused == r.Paused && p.BytesPerSecond == r.BytesPerSecond {
			b = previous.entries[p.Entries[0]]
			keep[b] = true
		} else {
			b = &accountBucket{expires: r.Expires, paused: r.Paused, changed: make(chan struct{})}
			if v := r.BytesPerSecond; v != 0 {
				burst := max(maxDatagram, int(v/100))
				b.limit = rate.NewLimiter(rate.Limit(v), burst)
				b.limit.AllowN(time.Now(), burst-int(v/100))
			}
		}
		for _, id := range r.Entries {
			next.entries[id] = b
		}
	}
	m.clients.replace(next.rules)
	m.accountLimits = next
	for id, w := range m.running {
		if g := w.flow.up.account; g != nil {
			g.active.Store(next.entries[id])
			if g.paused() && w.flow.up.guard != nil {
				w.flow.up.guard.active.interrupt()
			}
		}
	}
	for _, r := range previous.rules {
		if b := previous.entries[r.Entries[0]]; !keep[b] {
			close(b.changed)
		}
	}
}

// Read only counters already collected for these payload-metered entries.
// Never poll NAT, scan unrelated listeners, or write to the usage outbox.
func (m *Manager) AccountLimitReport() *spec.AccountReport {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.accountLimits.rules) == 0 {
		return nil
	}
	out := &spec.AccountReport{}
	for _, r := range m.accountLimits.rules {
		s := spec.AccountSample{AccountThresholds: r.AccountThresholds, Pool: r.Pool, Paused: r.Paused || r.Expires > 0 && time.Now().Unix() >= r.Expires, BytesPerSecond: r.BytesPerSecond, MaxIPs: r.MaxIPs, MaxConnections: r.MaxConnections}
		if r.MaxIPs > 0 || r.MaxConnections > 0 {
			s.IPs, s.Connections, s.Confirmed = m.clients.counts(r.Entries[0])
		}
		var epochs strings.Builder
		for _, id := range r.Entries {
			c := m.counters[id]
			w := m.running[id]
			if c == nil && w != nil && w.flow.up.account != nil && !w.cfg.Meter && r.Expires > 0 {
				s.Entries++
				epochs.WriteString(id)
				continue
			}
			if c == nil || w == nil || w.flow.up.account == nil || c.role != "entry" || c.ipBytes {
				continue
			}
			s.Entries++
			s.Bytes += c.rx.Load() + c.tx.Load()
			epochs.WriteString(c.epoch)
		}
		s.Epoch = identity.Hash(epochs.String())
		out.Pools = append(out.Pools, s)
	}
	return out
}
