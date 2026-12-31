package control

import (
	"context"
	"crypto/x509"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// An event can wake a Node but cannot carry an assignment, grant or
// credential. The assignment transaction and normal authenticated receipt
// remain the only authority, including during reverse-order compensation.
type nodeStream struct {
	notify         chan struct{}
	cancel         context.CancelFunc
	serial         uint64
	opened         time.Time
	protocol       string
	pending        wake
	lastAssignment wake
}
type wake struct {
	id         uint64
	ready      time.Time
	assignment bool
}
type eventHub struct {
	priority map[string]time.Time
	mu       sync.Mutex
	stopped  bool
	active   map[string]*nodeStream
}

const maxManagementStreams = 4096

func (h *eventHub) attach(parent context.Context, id, protocol string) (context.Context, *nodeStream) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped {
		return nil, nil
	}
	if old := h.active[id]; old != nil {
		old.cancel()
	} else if len(h.active) >= maxManagementStreams {
		return nil, nil
	}
	if h.active == nil {
		h.active = make(map[string]*nodeStream)
	}
	ctx, cancel := context.WithCancel(parent)
	n := &nodeStream{notify: make(chan struct{}, 1), cancel: cancel, protocol: protocol, opened: time.Now().UTC()}
	h.active[id] = n
	return ctx, n
}
func (h *eventHub) detach(id string, n *nodeStream) {
	h.mu.Lock()
	defer h.mu.Unlock()
	n.cancel()
	if h.active[id] == n {
		delete(h.active, id)
	}
}
func (h *eventHub) close(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if n := h.active[id]; n != nil {
		n.cancel()
		delete(h.active, id)
	}
}

// CloseManagementEvents lets HTTP Shutdown finish without waiting for the
// next keepalive. It is safe to call more than once.
func (s *Server) CloseManagementEvents() {
	s.channels.stop()
	h := &s.traffic.events
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stopped = true
	for id, n := range h.active {
		n.cancel()
		delete(h.active, id)
	}
}
func (h *eventHub) signal(id string, assignment bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := h.active[id]
	if n == nil {
		return
	}
	// The newest assignment supersedes any pending notification. A task
	// arriving before its send must not obscure the assignment's start time.
	if assignment || n.pending.id == 0 {
		n.serial++
		n.pending = wake{n.serial, time.Now().UTC(), assignment}
	}
	select {
	case n.notify <- struct{}{}:
	default:
	}
}
func (h *eventHub) take(id string, n *nodeStream) wake {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.active[id] != n {
		return wake{}
	}
	v := n.pending
	n.pending = wake{}
	if v.assignment {
		n.lastAssignment = v
	}
	return v
}
func (h *eventHub) sent(id string, serial uint64) wake {
	h.mu.Lock()
	defer h.mu.Unlock()
	if n := h.active[id]; n != nil && n.lastAssignment.id == serial {
		return n.lastAssignment
	}
	return wake{}
}
func (s *Server) wakeNode(id string) { s.traffic.events.signal(id, false) }
func (s *Server) managementCommitted(topic, id string) {
	switch topic {
	case "ix":
		s.ix.signal(true)
	case "access":
		s.access.reload.Store(true)
		s.access.notify()
	case "priority":
		s.traffic.events.expedite(id, time.Now())
	case "assignment", "task":
		s.traffic.events.signal(id, topic == "assignment")
	case "identity":
		s.ix.signal(true)
		s.traffic.reload.Store(true)
		s.traffic.events.close(id)
	}
}

// Check the handoff fence and active certificate before *each* frame. Never
// hold either the handoff gate or the writer mutex across a network write.
func (s *Server) canStream(peer *x509.Certificate) error {
	s.handoff.gate.RLock()
	defer s.handoff.gate.RUnlock()
	if s.updates.draining || s.handoff.stopped {
		return problem(503, "控制器正在交接")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A renewal keeps the signing key. Do not let an old stream return
	// with the superseded leaf after the new one has been issued.
	var stored string
	if !time.Now().Before(peer.NotAfter) || s.db.QueryRow("SELECT cert FROM nodes WHERE id=?", peer.Subject.CommonName).Scan(&stored) != nil {
		return problem(403, "节点凭据无效")
	}
	current, err := parse(stored)
	if err != nil || !peer.Equal(current) {
		return problem(403, "节点凭据无效")
	}
	if err := s.ensureCommunication(); err != nil {
		return err
	}
	policy := s.traffic.config.effective(peer.Subject.CommonName)
	if policy.Mode == "legacy" || policy.PollOnly {
		return problem(409, "当前节点使用轮询")
	}
	return nil
}
func (s *Server) managementEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" || r.URL.RawQuery != "" || r.ContentLength != 0 || r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.VerifiedChains[0]) == 0 {
		write(w, nil, problem(403, "需要已登记的节点证书"))
		return
	}
	peer := r.TLS.VerifiedChains[0][0]
	if err := s.canStream(peer); err != nil {
		write(w, nil, err)
		return
	}
	id := peer.Subject.CommonName
	events := &s.traffic.events
	ctx, n := events.attach(r.Context(), id, r.Proto)
	if n == nil {
		write(w, nil, problem(503, "节点事件通道繁忙"))
		return
	}
	defer events.detach(id, n)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w)
	frame := func(data string) bool {
		if ctx.Err() != nil {
			return false
		}
		// The CLI's WriteTimeout is an absolute deadline. Refresh it for
		// this response only, with a short deadline while flushing to a peer.
		if err := rc.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return false
		}
		if _, err := strings.NewReader(data).WriteTo(w); err != nil || rc.Flush() != nil {
			return false
		}
		return rc.SetWriteDeadline(time.Now().Add(spec.StreamSilence)) == nil
	}
	if !frame("id: 0\ndata: ready\n\n") {
		return
	}
	timer := time.NewTimer(spec.StreamKeepAlive)
	defer timer.Stop()
	for {
		entry := ": keep\n\n"
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-n.notify:
			v := events.take(id, n)
			if v.id == 0 {
				continue
			}
			entry = fmt.Sprintf("id: %d\ndata: %d\n\n", v.id, v.ready.UnixMilli())
		}
		if s.canStream(peer) != nil || !frame(entry) {
			return
		}
		timer.Reset(spec.StreamKeepAlive)
	}
}

func (s *Server) wakeSourceEntries() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.heartbeat != nil {
		for id := range s.heartbeat.entries {
			s.wakeNode(id)
		}
	}
}

// Carry only a scheduling bit. A node never sees a customer's balance,
// identity or price. This hint cannot grant traffic or renew an authority.
func lowMeteredBalance(rate meteredRate, wallet *meteredWallet) bool {
	if wallet == nil || !wallet.enabled || wallet.balance <= 0 {
		return false
	}
	threshold, valid := rate.price(1<<30, 0)
	return valid && wallet.balance <= max(1, threshold)
}
func (h *eventHub) expedite(id string, now time.Time) {
	h.mu.Lock()
	if h.priority == nil {
		h.priority = make(map[string]time.Time)
	}
	was := h.priority[id]
	if len(h.priority) >= maxManagementStreams && was.IsZero() {
		for key, until := range h.priority {
			if !now.Before(until) {
				delete(h.priority, key)
			}
		}
	}
	if len(h.priority) < maxManagementStreams || !was.IsZero() {
		h.priority[id] = now.Add(75 * time.Second)
	}
	h.mu.Unlock()
	if !now.Before(was) {
		h.signal(id, false)
	}
}
func (h *eventHub) priorityActive(id string, now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if now.Before(h.priority[id]) {
		return true
	}
	delete(h.priority, id)
	return false
}
