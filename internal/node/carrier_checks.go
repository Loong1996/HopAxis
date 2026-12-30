package node

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/observe"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Every lease is tied to the exact mTLS assignment and a locally approved
// concrete path. It shortens to eight seconds after management loss.
type nodeCarrier struct {
	id          string
	cancel      context.CancelFunc
	wake, start chan struct{}
	updates     chan spec.CarrierResult
	latest      *spec.CarrierResult
	wg          sync.WaitGroup
	seen        atomic.Int64
}

func (h *nodeCarrier) close() {
	if h.cancel != nil {
		h.cancel()
		h.cancel = nil
	}
	h.wg.Wait()
	h.wake, h.start, h.updates, h.latest = nil, nil, nil, nil
}
func (n *Node) carrierReport(r *spec.Report) {
	if len(r.Status.Drivers) >= spec.MaxNodeCapabilities {
		return
	}
	r.Status.Drivers = append(r.Status.Drivers, spec.CarrierFeature)
	if !n.negotiated(spec.CarrierFeature) {
		return
	}
	h := &n.carrier
	select {
	case v := <-h.updates:
		h.latest = &v
	default:
	}
	r.Carrier = h.latest
}
func (n *Node) carrierReply(ctx context.Context, r spec.Reply) {
	h := &n.carrier
	c := r.Carrier
	if !slices.Contains(r.Features, spec.CarrierFeature) || c == nil || c.ID == "" || r.Diverged || r.Target != nil ||
		r.Probe != nil || r.HealthChecks != nil && r.HealthChecks.Task != nil || c.Operation != n.applied.Operation || c.Generation != n.applied.Generation {
		if h.cancel != nil {
			h.close()
		}
		return
	}
	now := time.Now()
	h.seen.Store(now.Unix())
	if c.ID == h.id {
		if c.Start && h.start != nil {
			select {
			case h.start <- struct{}{}:
			default:
			}
		}
		return
	}
	h.close()
	h.id = c.ID
	ttl := time.Until(c.Expires)
	limit := c.Profile.Lease(48 * time.Second)
	child, cancel := context.WithTimeout(ctx, min(ttl, limit))
	h.cancel = cancel
	reject := func(code string) {
		cancel()
		h.latest = &spec.CarrierResult{ID: c.ID, Phase: "failed", Code: code}
		n.communication.quick = true
	}
	if ttl <= 0 || ttl > limit || len(c.ID) > 48 || c.Start || n.driver == nil {
		reject("expired")
		return
	}
	local := readHealthPermission(n.o.Driver.DataDir)
	index := slices.IndexFunc(local.Policy.Carriers, func(v spec.CarrierPath) bool { return v.Digest() == c.Path })
	if local.State != "ready" || index < 0 {
		reject("permission")
		return
	}
	p := local.Policy.Carriers[index]
	at := p.Index(n.o.ID)
	if at < 0 || at > 0 && at < len(p.Nodes)-1 && c.Secret != "" {
		reject("permission")
		return
	}
	var previous string
	if e := persist.Load(n.db, "network-tests/last-carrier", &previous); e != nil && !errors.Is(e, sql.ErrNoRows) || previous == c.ID || persist.Save(n.db, "network-tests/last-carrier", c.ID) != nil {
		reject("interrupted")
		return
	}
	cmd := *c
	wake, start, updates := make(chan struct{}, 1), make(chan struct{}, 1), make(chan spec.CarrierResult, 1)
	h.wake, h.start, h.updates = wake, start, updates
	publish := func(v spec.CarrierResult) {
		select {
		case <-updates:
		default:
		}
		v.ID = cmd.ID
		updates <- v
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	dir, node, m := n.o.Driver.DataDir, n.o.ID, n.driver
	h.wg.Go(func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-child.Done():
				return
			case now := <-tick.C:
				local := readHealthPermission(dir)
				if now.Unix()-h.seen.Load() > 8 || local.State != "ready" || !slices.ContainsFunc(local.Policy.Carriers, func(v spec.CarrierPath) bool { return v.Digest() == cmd.Path }) {
					cancel()
					return
				}
			}
		}
	})
	h.wg.Go(func() {
		defer cancel()
		runtime, e := m.StartCarrier(child, node, p, cmd)
		if e != nil {
			code := "runtime"
			if errors.Is(e, spec.ErrCarrierPermit) {
				code = "permission"
			}
			publish(spec.CarrierResult{Phase: "failed", Code: code})
			return
		}
		defer runtime.Close()
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		fail := func(code string) { publish(spec.CarrierResult{Phase: "failed", Code: code}) }
		until := time.Now().Add(9 * time.Second)
		for !runtime.Ready() {
			select {
			case <-child.Done():
				fail("cancelled")
				return
			case now := <-ticker.C:
				if now.After(until) {
					fail("not_ready")
					return
				}
			}
		}
		if at != len(p.Nodes)-1 {
			publish(spec.CarrierResult{Phase: "ready"})
		awaitStart:
			for {
				select {
				case <-child.Done():
					fail("cancelled")
					return
				case <-ticker.C:
					if !runtime.Ready() {
						fail("runtime")
						return
					}
				case <-start:
					if at == 0 {
						break awaitStart
					}
				}
			}
			publish(spec.CarrierResult{Phase: "running"})
		}
		result := observe.CarrierTransfer(child, node, p, cmd, runtime, publish)
		publish(result)
		if result.Phase == "done" && at == len(p.Nodes)-1 {
			<-child.Done()
		}
	})
}
