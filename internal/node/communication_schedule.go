package node

import (
	"context"
	"errors"
	"log"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updater"
)

func seconds(n int) time.Duration { return time.Duration(n) * time.Second }

func (n *Node) heartbeatInterval(now time.Time) int {
	c := &n.communication
	if !c.enabled() {
		return 2
	}
	p := c.hint.Policy
	interval := p.Heartbeat
	if c.idle {
		interval = p.Idle
	}
	if now.Before(c.liveUntil) {
		interval = min(interval, 3)
	}
	// A heartbeat at 8s lets the next 15s readiness check also refresh
	// the idle diagnostic lease. Active traffic and early wakes still
	// take precedence. A lost renewal cannot extend the local deadline.
	if c.source {
		renew := 5
		if c.idle {
			renew = 8
		}
		interval = min(interval, renew)
	}
	if n.ingress.current != nil || n.ingress.done != nil {
		interval = min(interval, 10)
	}
	// Preserve dynamic feedback and short-lived authorization renewals.
	if n.carrier.cancel != nil || n.ix.cancel != nil {
		interval = 1
	}
	if n.health.cancel != nil || (n.driver != nil && n.driver.SharedActive()) || len(n.accountLimits) > 0 || len(n.managementRelay.fronts) > 0 || len(n.managementRelay.client.Paths) > 0 {
		interval = min(interval, 2)
	}
	if n.kernels.state.Running != "" || n.observer.cancel != nil || c.urgent || c.hint.Priority && n.meter.business {
		interval = 1
	}
	return interval
}
func (n *Node) resourcePeriod(now time.Time) time.Duration {
	c := &n.communication
	if !c.enabled() {
		return 5 * time.Second
	}
	p := c.hint.Policy.Resources
	if now.Before(c.liveUntil) && c.hint.Live {
		p = min(p, 3)
	}
	if n.observer.cancel != nil {
		p = min(p, 2)
	}
	return seconds(p)
}
func (n *Node) usagePeriod() time.Duration {
	c := &n.communication
	if !c.enabled() {
		return n.reportPeriod()
	}
	if n.backlog || c.urgent || (c.hint.Priority && n.meter.business) {
		return time.Second
	}
	policy := c.hint.Policy
	if n.meter.business {
		interval := policy.Meter
		if n.driver != nil && n.driver.SharedActive() {
			interval = min(interval, 4)
		}
		// Leave a scheduling margin before the 10s accounting deadline.
		if c.hint.Billing || len(n.accountLimits) > 0 || c.limited {
			interval = min(5, interval)
		}
		return seconds(interval)
	}
	if c.idle {
		return seconds(policy.IdleUsage)
	}
	return seconds(policy.Usage)
}
func (n *Node) activity(now time.Time) bool {
	c := &n.communication
	if !c.enabled() {
		return false
	}
	opened, active := n.driver.ForwardingActivity()
	if opened != c.lastOpened || active || c.lastActive.IsZero() {
		c.lastActive = now
		c.lastOpened = opened
	}
	if n.meter.lastBusiness.After(c.lastActive) {
		c.lastActive = n.meter.lastBusiness
	}
	idle := now.Sub(c.lastActive) >= seconds(c.hint.Policy.IdleAfter) && !c.urgent && n.kernels.state.Running == "" && n.observer.cancel == nil
	if c.idle == idle {
		return false
	}
	c.idle = idle
	c.nextTraffic = time.Time{}
	return true
}

func (n *Node) quotaUrgent(r *spec.LimitReport, now time.Time) bool {
	c := &n.communication
	if c.limitGeneration != n.applied.Generation {
		c.limitGeneration = n.applied.Generation
		c.limited = slices.ContainsFunc(n.applied.Listeners, func(l spec.Listener) bool {
			return l.Limits != nil && (l.Limits.QuotaBytes > 0 || l.Limits.ExpiresAt != "")
		})
	}
	if !c.limited || r == nil {
		return false
	}
	remaining := map[string]uint64{}
	for _, entry := range r.Entries {
		if entry.Paused == "" {
			remaining[entry.ServiceID] = entry.UsedBytes
		}
	}
	for _, l := range n.applied.Listeners {
		if l.Limits == nil {
			continue
		}
		used, ok := remaining[l.ServiceID]
		if !ok {
			continue
		}
		if q := l.Limits.QuotaBytes; q > 0 && used >= q-q/10 {
			return true
		}
		if expiry, e := time.Parse(time.RFC3339, l.Limits.ExpiresAt); e == nil && expiry.After(now) && expiry.Sub(now) < 30*time.Second {
			return true
		}
	}
	return false
}

func before(t, u time.Time) time.Time {
	if t.Before(u) {
		return t
	}
	return u
}

// A single loop owns assignment application, all receipts and all retries.
// Deadlines are independent. A pending event interrupts the timer immediately;
// a reconnect cannot reset backoff on every progress update.
func (n *Node) loop(ctx context.Context) error {
	c := &n.communication
	defer c.stopStream()
	var nextSync, nextSample time.Time
	var metricError string
	delay := time.Second
	timer := time.NewTimer(0)
	defer timer.Stop()
	for ctx.Err() == nil {
		now := time.Now()
		n.expireIngress(now)
		if !now.Before(nextSample) {
			beforeSample := metricError
			metricError = ""
			if err := n.sample(); err != nil {
				metricError = err.Error()
				log.Printf("用量采样失败 %v", err)
			}
			nextSample = now.Add(n.sampleInterval())
			if beforeSample != metricError && delay == time.Second {
				nextSync = time.Time{}
			}
		}
		n.ensureStream(ctx, now)
		if n.activity(now) && delay == time.Second {
			nextSync = time.Time{}
		}
		send := c.lastBatch.IsZero() || !now.Before(c.lastBatch.Add(n.usagePeriod()))
		if delay == time.Second && c.enabled() && !n.diverged {
			if send || c.quick || !now.Before(c.nextResource) || !now.Before(c.nextInventory) || !now.Before(c.nextReconcile) ||
				!n.kernels.nextReport.IsZero() && !now.Before(n.kernels.nextReport) ||
				!n.externalServices.next.IsZero() && !now.Before(n.externalServices.next) {
				nextSync = time.Time{}
			}
		}
		if !now.Before(nextSync) {
			c.quick = false
			updated, err := n.exchange(ctx, send, metricError)
			switch {
			case errors.Is(err, updater.ErrRestart):
				return err
			case ctx.Err() != nil:
				return nil
			case errors.Is(err, errWaitingToken):
				nextSync = now.Add(10 * time.Second)
			case err != nil:
				log.Printf("管理连接异常，保留已确认版本 %v", err)
				c.counter.add(func(v *spec.ManagementBytes) { v.Retries++ })
				nextSync = time.Now().Add(delay)
				delay = min(30*time.Second, delay*2)
				if n.tryRecovery(ctx) {
					nextSync = time.Time{}
					delay = time.Second
					continue
				}
				if n.recovery.offer.Window != "" {
					nextSync = before(nextSync, n.recovery.probe)
				}
			default:
				n.recovery.offer = spec.Rejoin{}
				n.refreshEscrow(ctx)
				if delay > time.Second {
					c.nextTraffic = time.Time{}
				}
				delay = time.Second
				if send {
					c.lastBatch = now
				}
				if !n.diverged && (updated || c.quick) {
					nextSync = time.Time{}
					if updated {
						nextSample = time.Time{}
					}
					continue
				}
				c.interval = n.heartbeatInterval(now)
				if n.download.id != "" {
					c.interval = max(1, min(2, c.interval))
				}
				nextSync = now.Add(seconds(c.interval))
				if c.enabled() {
					c.counter.save(n.db, false)
				}
			}
		}
		// Never spin on a past timestamp while the writer is backing off.
		at := before(nextSync, nextSample)
		if delay == time.Second && c.enabled() && !n.diverged {
			at = before(at, c.lastBatch.Add(n.usagePeriod()))
			at = before(at, c.nextResource)
			at = before(at, c.nextInventory)
			at = before(at, c.nextReconcile)
			if !n.kernels.nextReport.IsZero() {
				at = before(at, n.kernels.nextReport)
			}
			if !n.externalServices.next.IsZero() {
				at = before(at, n.externalServices.next)
			}
		}
		var kernelDone <-chan spec.KernelReceipt
		if n.kernels.state.Running != "" {
			kernelDone = n.kernels.done
		}
		timer.Reset(max(10*time.Millisecond, min(time.Second, time.Until(at))))
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		case task := <-n.local.rebindWork():
			task.result <- n.rebind(ctx, task)
			nextSync = time.Time{}
			delay = time.Second
		case <-n.local.wakeup():
			nextSync = time.Time{}
			delay = time.Second
		case <-n.driver.StatusChanged():
			if delay == time.Second {
				nextSync, nextSample = time.Time{}, time.Time{}
				c.urgent = true
			}
		case result := <-n.ingress.done:
			changed := n.ingress.receipt != result.receipt
			n.ingress.accept(result)
			if changed && delay == time.Second {
				nextSync = time.Time{}
			}
		case <-n.download.wake:
			if delay == time.Second {
				nextSync = time.Time{}
			}
		case <-n.ix.wake:
			if delay == time.Second {
				nextSync = time.Time{}
			}
		case <-n.carrier.wake:
			if delay == time.Second {
				nextSync = time.Time{}
			}
		case <-n.health.wake:
			if delay == time.Second {
				nextSync = time.Time{}
			}
		case <-n.observer.wakeup():
			if delay == time.Second {
				nextSync = time.Time{}
			}
		case event := <-c.streamUpdates():
			if n.streamPullDue(event, delay) {
				nextSync = time.Time{}
			}
		case receipt := <-kernelDone:
			k := &n.kernels
			k.cancel()
			k.cancel, k.done = nil, nil
			k.complete(receipt)
			if delay == time.Second {
				nextSync = time.Time{}
			}
		}
	}
	return nil
}

// The same single writer samples during a stalled request. Its owner does
// not read the meter or apply a reply until this function's stop has joined
// the worker. Fast requests allocate only a timer, no extra goroutine.
func (n *Node) sampleDuringRequest() func() {
	if n.driver == nil || n.db == nil || n.meter.when.IsZero() {
		return func() {}
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	interval := n.sampleInterval()
	t := time.AfterFunc(time.Until(n.meter.when.Add(interval)), func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			if err := n.sample(); err != nil {
				log.Printf("管理请求等待期间用量采样失败 %v", err)
			}
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
		}
	})
	return func() {
		if !t.Stop() {
			close(stop)
			<-done
		}
	}
}
