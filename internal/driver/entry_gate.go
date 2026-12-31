package driver

import (
	"context"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"sync"
	"sync/atomic"
)

type entryBlocks struct {
	state atomic.Pointer[map[string]int]
}
type ingressSessions struct {
	mu     sync.Mutex
	parent context.Context
	stop   context.CancelFunc
}

func (s *ingressSessions) retire() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stop != nil {
		s.stop()
		s.stop = nil
		s.parent = nil
	}
}
func (w *worker) admissionContext() (context.Context, bool) {
	if w.cfg.Role != "entry" {
		return w.ctx, true
	}
	s := &w.ingress
	s.mu.Lock()
	defer s.mu.Unlock()
	if w.slots.offline.stopped() {
		return nil, false
	}
	if state := w.slots.entries.state.Load(); state != nil && (*state)[w.cfg.ID] != 0 {
		return nil, false
	}
	if s.parent == nil {
		s.parent, s.stop = context.WithCancel(w.ctx)
	}
	return s.parent, true
}
func (m *Manager) SetEntryGate(g spec.EntryGate) {
	mask := map[string]int{}
	for _, v := range g.Quota {
		mask[v] = 1
	}
	for _, v := range g.Stop {
		mask[v] = 2
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.slots.entries.state.Store(&mask)
	for _, id := range g.Stop {
		if w := m.running[id]; w != nil && w.cfg.Role == "entry" {
			w.ingress.retire()
		}
	}
}
