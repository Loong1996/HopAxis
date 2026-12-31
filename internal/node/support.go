package node

import (
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/nodegrant"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type supportRuntime struct {
	enabled bool
	online  bool
	events  []spec.SupportEvent
	pending *spec.SupportReceipt
	last    string
	until   int64
}

func (x *supportRuntime) init() {
	x.enabled = nodegrant.Enabled(nodegrant.Support)
}
func (x *supportRuntime) add(code string) {
	if !x.enabled {
		return
	}
	now := time.Now().Unix()
	if n := len(x.events); n > 0 && x.events[n-1].Code == code && now-x.events[n-1].At < 60 {
		return
	}
	x.events = append(x.events, spec.SupportEvent{At: now, Code: code})
	if len(x.events) > 32 {
		x.events = x.events[len(x.events)-32:]
	}
}
func (n *Node) supportReport(r *spec.Report) {
	x := &n.support
	if !x.enabled || len(r.Status.Drivers) >= spec.MaxNodeCapabilities {
		return
	}
	r.Status.Drivers = append(r.Status.Drivers, spec.SupportFeature)
	if r.Status.Error != "" {
		x.add("driver")
	}
	if r.Status.MeterError != "" {
		x.add("meter")
	}
	if r.Maintenance != nil {
		x.add("maintenance")
	}
	if r.Probe != nil {
		x.add("probe")
	}
	if x.pending != nil && time.Now().Unix() > x.until {
		x.pending = nil
	}
	if n.negotiated(spec.SupportFeature) {
		r.Support = x.pending
	}
}
func (n *Node) supportReply(r spec.Reply) {
	x := &n.support
	if !x.enabled || !n.negotiated(spec.SupportFeature) {
		return
	}
	if !x.online {
		x.add("online")
		x.online = true
	}
	if x.pending != nil && r.SupportAck == x.pending.ID {
		x.pending = nil
	}
	if req := r.Support; req != nil && req.Valid(time.Now()) && x.last != req.ID {
		v := spec.SupportSnapshot(req.ID)
		v.Mode = "legacy"
		if n.communication.enabled() {
			v.Mode = "poll"
			if n.communication.stream != nil {
				v.Mode = "sse"
			}
		}
		v.Events = slices.DeleteFunc(slices.Clone(x.events), func(x spec.SupportEvent) bool { return x.At < time.Now().Unix()-86400 })
		x.pending = &v
		x.last = req.ID
		x.until = req.Until
		n.communication.quick = true
	}
}
