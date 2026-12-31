package node

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

var errSnapshotRequired = errors.New("controller requested a complete exchange")

var usageCompressors = sync.Pool{New: func() any {
	z, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
	return z
}}

// A small heartbeat is usually smaller than a gzip stream. Compress only
// substantial usage reports, never receipts or source credentials.
func compressPulse(body []byte, p spec.Pulse) ([]byte, bool) {
	if len(body) < 2048 || p.Usage == nil || p.Delta != nil {
		return body, false
	}
	var out bytes.Buffer
	z := usageCompressors.Get().(*gzip.Writer)
	z.Reset(&out)
	_, _ = z.Write(body)
	_ = z.Close()
	z.Reset(io.Discard)
	usageCompressors.Put(z)
	if out.Len() >= len(body)*7/8 {
		return body, false
	}
	return out.Bytes(), true
}

func (c *communication) configure(reply spec.Reply, now time.Time) error {
	if reply.Diverged {
		return nil
	}
	cfg := reply.Communication
	if cfg == nil || !slices.Contains(reply.Features, spec.CommunicationFeature) {
		c.hint = nil
		c.base, c.kernel, c.external = nil, nil, nil
		c.stable = spec.StableReply{}
		c.liveUntil = time.Time{}
		c.stopStream()
		return nil
	}
	p, e := cfg.Policy.Resolve()
	if e != nil || p.Mode == "legacy" || len(cfg.LiveServices) > 256 {
		return errors.New("invalid management scheduling policy")
	}
	if !c.enabled() || c.hint.Policy != p {
		c.nextReconcile, c.nextInventory, c.nextTraffic, c.nextResource = time.Time{}, time.Time{}, time.Time{}, time.Time{}
		c.force = true
		c.quick = true
	}
	if c.boot == "" {
		c.boot = identity.Random()[:20]
	}
	if c.lastActive.IsZero() {
		c.lastActive = now
	}
	if cfg.Live || len(cfg.LiveServices) > 0 {
		if !now.Before(c.liveUntil) || c.hint == nil || cfg.Live != c.hint.Live || !slices.Equal(cfg.LiveServices, c.hint.LiveServices) {
			c.nextResource = time.Time{}
			c.quick = true
			c.nextTraffic = time.Time{}
		}
		c.liveUntil = now.Add(spec.LiveLease)
	} else {
		if !c.liveUntil.IsZero() {
			c.nextTraffic = time.Time{}
		}
		c.liveUntil = time.Time{}
	}
	cfg.Policy = p
	c.hint = cfg
	c.stable = reply.Stable()
	c.source = reply.Sources != nil
	return nil
}

func (n *Node) liveSamples(now time.Time) []spec.LiveSample {
	c := &n.communication
	if !now.Before(c.liveUntil) || len(c.hint.LiveServices) == 0 {
		return nil
	}
	selected := make(map[string]spec.LiveSample, len(c.hint.LiveServices))
	for _, id := range c.hint.LiveServices {
		selected[id] = spec.LiveSample{Service: id}
	}
	// Stats retains retired counters for durable settlement. Live views
	// deliberately use only current, metered listeners of the selected
	// service. Current epochs follow retired instances of the same ID.
	active := make(map[string]spec.Counter)
	for _, x := range n.driver.Stats() {
		if _, ok := selected[x.ServiceID]; ok && x.Role == "entry" {
			active[x.ID] = x
		}
	}
	for _, l := range n.applied.Listeners {
		x, ok := active[l.ID]
		if !ok || !l.Meter || l.Role != "entry" || l.ServiceID != x.ServiceID {
			continue
		}
		sample := selected[x.ServiceID]
		sample.RX += x.RX
		sample.TX += x.TX
		sample.At = now.UnixMilli()
		sample.Incomplete = sample.Incomplete || x.Incomplete
		selected[x.ServiceID] = sample
	}
	var rows []spec.LiveSample
	for _, id := range c.hint.LiveServices {
		if v := selected[id]; v.At != 0 {
			rows = append(rows, v)
		}
	}
	return rows
}

// Build each delta from a fresh local report. Cached acknowledgements or
// time-sensitive authorization are never fed into a future request.
func (n *Node) buildPulse(r spec.Report, now time.Time) spec.Pulse {
	c := &n.communication
	p := spec.Pulse{Boot: c.boot, Applied: r.Applied, Receipt: c.receipt, Reconcile: c.force || !now.Before(c.nextReconcile)}
	if !p.Reconcile {
		p.Known = c.stable.Digest()
	} else if r.Applied > 0 {
		p.Configuration = spec.ConfigurationDigest(n.applied)
	}
	inventory := !now.Before(c.nextInventory) || c.force
	if inventory {
		c.model = cpuModel()
	}
	base := spec.PulseBase{Operation: r.Operation, Status: r.Status, CPUModel: c.model}
	base.Status.RXRate, base.Status.TXRate = 0, 0
	base.Status.Resources = spec.ResourceInventory(r.Status.Resources)
	if inventory || c.base == nil || !reflect.DeepEqual(c.base, &base) {
		p.Base = &base
	}
	if c.force || !now.Before(c.nextResource) || p.Base != nil {
		if !n.meter.when.IsZero() {
			p.Rates = &spec.RateSample{At: n.meter.when.UnixMilli(), RX: r.Status.RXRate, TX: r.Status.TXRate}
		}
		if r.Status.Resources != nil {
			values := *r.Status.Resources
			spec.MergeResourceInventory(&values, nil)
			p.Resources = &values
		}
	}
	if !inventory && r.Kernels != nil && r.Kernels.Running == "" && r.Kernels.Receipt == nil && c.kernel != nil &&
		c.kernel.Running == "" && c.kernel.Receipt == nil && reflect.DeepEqual(c.kernel.KernelInventory, r.Kernels.KernelInventory) {
		p.KernelChecked = &r.Kernels.Checked
		r.Kernels = nil
	}
	if !inventory && r.ExternalServices != nil && reflect.DeepEqual(c.external, r.ExternalServices) {
		p.ExternalChecked = true
		r.ExternalServices = nil
	}
	p.Queue, r.Queue = r.Queue, nil
	p.Usage = spec.CompactUsage(r.Batch)
	r.Batch = nil
	r.Status = spec.NodeStatus{}
	r.Operation = ""
	r.Applied = 0
	if !reflect.DeepEqual(r, spec.Report{}) {
		p.Delta = &r
	}
	if c.force || !now.Before(c.nextTraffic) {
		v := c.counter.get()
		v.Interval = max(1, n.heartbeatInterval(now))
		v.Idle = c.idle
		v.Mode = c.hint.Policy.Mode
		for id, relay := range n.managementRelay.fronts {
			if v.Relays == nil {
				v.Relays = make(map[string]spec.BytePair)
			}
			v.Relays[id] = relay.Traffic()
		}
		v.Stream, v.Reason, v.Protocol = c.streamState, c.reason, c.protocol
		v.ReconnectMS = c.reconnectMS
		p.Traffic = &v
	}
	p.Live = n.liveSamples(now)
	return p
}

func (n *Node) sendReport(ctx context.Context, r spec.Report, reply *spec.Reply) error {
	if !n.negotiated(spec.ExtendedCapabilities) {
		r.Status.Drivers = legacyCapabilities(r.Status.Drivers)
	}
	c := &n.communication
	now := time.Now()
	if c.enabled() {
		p := n.buildPulse(r, now)
		var delta spec.PulseReply
		err := n.post(ctx, "pulse", p, &delta)
		switch {
		case err == nil:
			if delta.Delta != nil {
				*reply = *delta.Delta
			}
			stable := c.stable
			if delta.Changed != nil {
				stable = *delta.Changed
			}
			reply.SetStable(stable)
			if !reply.Diverged {
				policy := c.hint.Policy
				if p.Base != nil {
					c.base = p.Base
				}
				// A recovered peer can accept the full baseline before either
				// readiness check is due. Forget unsent inventories then, so
				// the next check sends actual data instead of a stale reference.
				// A needless reset would also lose any single-use diagnostics.
				if c.force || r.Kernels != nil {
					c.kernel = r.Kernels
				}
				if c.force || r.ExternalServices != nil {
					c.external = r.ExternalServices
				}
				if p.Reconcile {
					c.nextReconcile = now.Add(seconds(policy.Reconcile))
				}
				if c.force || !now.Before(c.nextInventory) {
					c.nextInventory = now.Add(seconds(policy.Inventory))
				}
				if p.Traffic != nil {
					c.nextTraffic = now.Add(time.Minute)
				}
				if p.Rates != nil || p.Resources != nil {
					c.nextResource = now.Add(n.resourcePeriod(now))
				}
				c.force = false
				if reply.Target == nil && c.receipt != nil {
					c.receipt = nil
				}
				if reply.Target != nil && c.receipt != nil {
					c.receipt.Fetched = time.Now().UnixMilli()
				}
			}
			return c.configure(*reply, now)
		case errors.Is(err, errSnapshotRequired):
			// A restart, eviction or downgrade does not invalidate local
			// identity or clear the durable outbox. Retry the original
			// authenticated report immediately with the legacy schema.
			c.base, c.kernel, c.external = nil, nil, nil
			c.force = true
			c.quick = true
			c.hint = nil
			c.stopStream()
			n.features = nil
			// Allow-list original fields so future task extensions cannot
			// leak through the immediate retry to a strict older server.
			r = spec.Report{
				Status: r.Status, Applied: r.Applied, Rejected: r.Rejected, Operation: r.Operation,
				Batch: r.Batch, AccountLimits: legacyAccountFeedback(r.AccountLimits),
			}
			r.Status.Drivers = legacyCapabilities(r.Status.Drivers)
			r.Status.Limits = n.compatibleLimits(r.Status.Limits)
			n.kernels.nextReport = time.Time{}
			n.externalServices.next = time.Time{}
		default:
			return err
		}
	}
	if err := n.post(ctx, "exchange", r, reply); err != nil {
		return err
	}
	return c.configure(*reply, now)
}

func (c *communication) countPost(encoded []byte, body any) {
	var meter uint64
	var batch bool
	switch v := body.(type) {
	case spec.Pulse:
		if v.Usage != nil {
			x, _ := json.Marshal(v.Usage)
			meter = uint64(len(x))
			batch = true
		}
	case spec.Report:
		if v.Batch != nil {
			x, _ := json.Marshal(v.Batch)
			meter = uint64(len(x))
			batch = true
		}
	}
	c.counter.add(func(v *spec.ManagementBytes) {
		v.Requests++
		v.App.Out += uint64(len(encoded))
		v.MeterBytes += meter
		if batch {
			v.Batches++
		}
	})
}
func pulseReset(code int) bool {
	return code == http.StatusBadRequest || code == http.StatusConflict || code == http.StatusNotFound || code == http.StatusMethodNotAllowed || code == http.StatusUnsupportedMediaType
}
