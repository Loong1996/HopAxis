package driver

import (
	"context"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type targetSample struct {
	down, failed bool
	since        time.Time
	last         time.Time
}
type targetHealth struct {
	mu       sync.Mutex
	changed  chan struct{}
	pool     *spec.TargetPool
	samples  []targetSample
	selected int
	checked  time.Time
}

func (s *targetHealth) resetLocked(p *spec.TargetPool) {
	if s.pool == p {
		return
	}
	if prior := s.pool; prior == nil || prior.NoFailback != p.NoFailback || prior.ProbeSeconds != p.ProbeSeconds || prior.FailSeconds != p.FailSeconds || prior.RecoverSeconds != p.RecoverSeconds || !slices.Equal(prior.Addresses, p.Addresses) {
		s.samples = make([]targetSample, len(p.Addresses))
		s.selected = 0
		s.checked = time.Time{}
	}
	s.pool = p
}

// Do not treat long suspend intervals as evidence of continuous failure or
// recovery. A negative result cannot force an existing session to move.
func (s *targetHealth) update(p *spec.TargetPool, i int, ok bool, at time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resetLocked(p)
	point := &s.samples[i]
	gap := at.Sub(point.last)
	if !point.last.IsZero() && gap < 0 {
		return false
	}
	if point.since.IsZero() || point.failed == ok || gap > time.Duration(max(3*p.ProbeSeconds, 40))*time.Second {
		point.since = at
	}
	point.failed = !ok
	point.last = at
	s.checked = at
	prevDown, prevSelection := point.down, s.selected
	threshold := p.FailSeconds
	if ok {
		threshold = p.RecoverSeconds
	}
	if at.Sub(point.since) >= time.Duration(threshold)*time.Second {
		point.down = !ok
	}
	if !p.NoFailback || s.selected < 0 || s.samples[s.selected].down {
		s.selected = -1
		for j, item := range s.samples {
			if !item.down {
				s.selected = j
				break
			}
		}
	}
	return prevDown != point.down || prevSelection != s.selected
}
func (s *targetHealth) rank(p *spec.TargetPool, order []int) []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A client accepted on an earlier revision must not reset newer observations.
	if s.pool == nil || !slices.Equal(s.pool.Addresses, p.Addresses) {
		return order
	}
	cut := order[:0]
	for _, i := range order {
		if !s.samples[i].down {
			cut = append(cut, i)
		}
	}
	if k := slices.Index(cut, s.selected); k > 0 {
		copy(cut[1:k+1], cut[:k])
		cut[0] = s.selected
	}
	return cut
}
func (s *targetHealth) report(p *spec.TargetPool, v *spec.ExitStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resetLocked(p)
	v.PreferredTarget = s.selected + 1
	for i, sample := range s.samples {
		if sample.down {
			v.FailedTargets |= 1 << i
		}
	}
	if !s.checked.IsZero() {
		v.CheckedTargets = s.checked.Unix()
	}
}
func (w *worker) observeTargets() {
	// Leave capacity for application dials. Busy or paused intervals are
	// unknown, not failures, and are never replayed in a catch-up burst.
	for {
		cfg := w.policy.Load()
		if cfg.Targets == nil || cfg.Targets.ProbeSeconds == 0 {
			return
		}
		period := time.Duration(cfg.Targets.ProbeSeconds) * time.Second
		timer := time.NewTimer(period)
		for i, addr := range cfg.Targets.Addresses {
			if w.ctx.Err() != nil {
				timer.Stop()
				return
			}
			if w.policy.Load() != cfg {
				break
			}
			parent, ok := w.admissionContext()
			if !ok || w.flow.up.account.paused() {
				break
			}
			if g := w.flow.up.guard; g != nil && g.state(time.Now()).Paused != "" {
				break
			}
			select {
			case w.slots.targetChecks <- struct{}{}:
				if !w.slots.targetRate.Allow() {
					<-w.slots.targetChecks
					continue
				}
				ctx, stop := context.WithTimeout(parent, 2*time.Second)
				conn, err := w.dialContext(ctx, "tcp", addr, netip.Addr{})
				if conn != nil {
					conn.Close()
				}
				stop()
				<-w.slots.targetChecks
				if parent.Err() == nil && w.policy.Load() == cfg && w.targets.update(cfg.Targets, i, err == nil, time.Now()) {
					select {
					case w.slots.changed <- struct{}{}:
					default:
					}
				}
			default:
			}
		}
		select {
		case <-w.ctx.Done():
			timer.Stop()
			return
		case <-w.targets.changed:
			timer.Stop()
		case <-timer.C:
		}
	}
}
