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
	trace  observe.TraceRunner
	sample observe.Sampler
	cancel context.CancelFunc
	wg     sync.WaitGroup
	result chan spec.ProbeResult
	latest *spec.ProbeResult
	id     string
}

func (o *observation) close() {
	if o.cancel != nil {
		o.cancel()
	}
	o.wg.Wait()
}

func (n *Node) observeReport(r *spec.Report) {
	o := &n.observer
	sample := *o.sample.Read(n.o.Driver.DataDir)
	if slices.Contains(n.features, spec.TraceFeature) {
		sample.AppliedGeneration = n.applied.Generation
	} else if sample.LinuxTools != nil {
		tools := *sample.LinuxTools
		tools.TraceEnabled = false
		sample.LinuxTools = &tools
	}
	r.Status.Resources = &sample
	for {
		select {
		case result := <-o.result:
			o.latest = &result
		default:
			r.Probe = o.latest
			return
		}
	}
}

func (n *Node) observeReply(ctx context.Context, reply spec.Reply) {
	o := &n.observer
	if o.latest != nil && o.latest.ID == reply.ProbeAck {
		o.latest = nil
	}
	task := reply.Probe
	if reply.Target != nil || task == nil || task.ID != o.id {
		if o.cancel != nil {
			o.cancel()
			o.cancel = nil
		}
	}
	if reply.Target != nil || task == nil || task.ID == o.id {
		return
	}
	o.id = task.ID
	o.latest = nil
	result := make(chan spec.ProbeResult, 3)
	o.result = result
	timeout := min(time.Until(task.Expires), 28*time.Second)
	child, cancel := context.WithTimeout(ctx, timeout)
	o.cancel = cancel
	applied := n.applied
	o.wg.Go(func() {
		defer cancel()
		if task.Trace != nil || task.Kind == "traceroute" || task.Kind == "mtr" {
			result <- o.trace.Run(child, *task, n.o.ID, applied)
			return
		}
		observe.Run(child, *task, n.o.ID, applied.Listeners, func(r spec.ProbeResult) { result <- r })
	})
}
