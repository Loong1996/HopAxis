package node

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/observe"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Heartbeats never block on a running test. Results live until acknowledgement
// or expiry, and replaying the same command cannot start a second transfer.
type observation struct {
	exits   exitSampler
	trace   observe.TraceRunner
	sample  observe.Sampler
	cancel  context.CancelFunc
	renewal *time.Timer
	wg      sync.WaitGroup
	result  chan spec.ProbeResult
	wake    chan struct{}
	latest  *spec.ProbeResult
	id      string
}

// Only the management loop reads or replaces wake. A worker captures the
// channel for its own task so a cancelled test cannot wake a later one.
func (o *observation) wakeup() <-chan struct{} { return o.wake }

func (o *observation) close() {
	if o.cancel != nil {
		o.cancel()
	}
	if o.renewal != nil {
		o.renewal.Stop()
	}
	o.exits.stop()
	o.wg.Wait()
}

func (n *Node) observeReport(r *spec.Report) {
	o := &n.observer
	sample := *o.sample.ReadSince(n.o.Driver.DataDir, n.resourcePeriod(time.Now()))
	sample.ProbePort = observe.EffectiveProbePort(n.o.ID, n.applied.Listeners, n.settings.Active.ProbePort)
	if n.automaticProbePort() && sample.ProbePort > 0 && len(r.Status.Drivers) < spec.MaxNodeCapabilities {
		r.Status.Drivers = append(r.Status.Drivers, spec.AutoPortFeature)
	}
	sample.Speed = slices.Contains(n.features, spec.SpeedFeature)
	if sample.Speed && len(r.Status.Drivers) < spec.MaxNodeCapabilities {
		r.Status.Drivers = append(r.Status.Drivers, spec.LongSpeedFeature)
	}
	if sample.Speed || slices.Contains(n.features, spec.TraceFeature) {
		sample.AppliedGeneration = n.applied.Generation
	}
	modern := slices.Contains(n.features, spec.RouteProbeFeature)
	if modern && len(r.Status.Drivers) < spec.MaxNodeCapabilities {
		r.Status.Drivers = append(r.Status.Drivers, spec.RouteProbeFeature)
	}
	if sample.LinuxTools != nil {
		tools := *sample.LinuxTools
		tools.TraceEnabled = tools.TraceEnabled && !n.settings.Active.NoTrace && slices.Contains(n.features, spec.TraceFeature)
		tools.Builtin = modern && tools.TraceEnabled
		sample.LinuxTools = &tools
	}
	r.Status.Resources = &sample
	r.PublicExit = o.exits.report(&sample)
	for {
		select {
		case result := <-o.result:
			o.latest = &result
		default:
			// Never replay v2 samples to a controller that has rolled back.
			if v := o.latest; v != nil && !sample.Speed && (v.Upload != nil && len(v.Upload.Samples) > 0 ||
				v.Download != nil && len(v.Download.Samples) > 0) {
				return
			}
			if o.latest != nil && o.latest.Datagram != nil && !modern {
				return
			}
			r.Probe = o.latest
			return
		}
	}
}

func (n *Node) observeReply(ctx context.Context, reply spec.Reply) {
	o := &n.observer
	o.exits.update(ctx, reply.Features, time.Now(), &o.wg)
	if o.latest != nil && o.latest.ID == reply.ProbeAck {
		o.latest = nil
	}
	task := reply.Probe
	if o.renewal != nil {
		if reply.Target != nil || task == nil || task.ID != o.id || !task.ExtendedSpeed() {
			o.renewal.Stop()
			o.renewal = nil
		} else {
			o.renewal.Reset(8 * time.Second)
		}
	}
	if reply.Target != nil || task == nil || task.ID != o.id {
		if o.cancel != nil {
			o.cancel()
			o.cancel = nil
			o.wake = nil
		}
	}
	if reply.Target != nil || task == nil || task.ID == o.id {
		return
	}
	o.id = task.ID
	o.latest = nil
	// One immutable snapshot replaces the previous one. A slow or offline
	// controller must never block the transfer or retain an unbounded queue.
	result := make(chan spec.ProbeResult, 1)
	wake := make(chan struct{}, 1)
	o.wake = wake
	publish := func(r spec.ProbeResult) {
		select {
		case <-result:
		default:
		}
		result <- r
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	o.result = result
	limit := 28 * time.Second
	if task.ExtendedSpeed() {
		limit = task.Speed.Profile.Lease(limit)
	}
	timeout := min(time.Until(task.Expires), limit)
	child, cancel := context.WithTimeout(ctx, timeout)
	o.cancel = cancel
	if task.ExtendedSpeed() {
		// A lost management connection cannot keep a long test running.
		o.renewal = time.AfterFunc(8*time.Second, cancel)
	}
	applied := n.applied
	settings := n.settings.Active
	localTask := *task
	localTask.LocalProbePort = settings.ProbePort
	task = &localTask
	if task.IXLease != "" {
		local := *task
		local.VerifiedPort = n.useIXPort(*task)
		task = &local
	}
	allowSpeed := slices.Contains(n.features, spec.SpeedFeature)
	blocked := task.Speed != nil && slices.Contains(n.blockedRelays, task.Speed.NextListener)
	modern := n.negotiated(spec.RouteProbeFeature) && slices.Contains(reply.Features, spec.RouteProbeFeature)
	if task.Datagram != nil && task.Datagram.NextListener != "" && slices.Contains(n.blockedRelays, task.Datagram.NextListener) {
		blocked = true
	}
	o.wg.Go(func() {
		defer cancel()
		if task.Datagram != nil || task.Kind == spec.DatagramKind {
			if !modern || blocked || reply.Diverged || timeout <= 0 {
				publish(spec.ProbeResult{ID: task.ID, Status: "failed", Error: "UDP 测量未授权或配置已变化"})
				return
			}
			observe.RunDatagram(child, *task, n.o.ID, applied, publish)
			return
		}
		if b := task.Speed; b != nil && (!allowSpeed || blocked || task.Trace != nil || len(b.ExtraPeers) > 0 && (!modern || !task.Receive) || b.Operation == "" ||
			b.Operation != applied.Operation || b.Generation <= 0 || b.Generation != applied.Generation || timeout <= 0) {
			publish(spec.ProbeResult{ID: task.ID, Status: "failed", Error: "测速授权已过期、出口已暂停或本机已应用的配置不符"})
			return
		}
		if task.Trace != nil || task.Kind == "traceroute" || task.Kind == "mtr" {
			if task.Trace == nil || !settings.AllowsTrace(task.ListenerID, task.Trace.Node, task.Endpoint) {
				publish(spec.ProbeResult{ID: task.ID, Status: "failed", Error: "该区段未获节点诊断授权"})
				return
			}
			publish(o.trace.Run(child, *task, n.o.ID, applied))
			return
		}
		observe.Run(child, *task, n.o.ID, applied.Listeners, publish)
	})
}
