package control

import (
	"net/netip"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Diagnostic counters are volatile. They never enter usage batches, backups,
// customer APIs or the notification outbox. Changes are computed only inside
// one listener incarnation on one authenticated node and assignment.
type flowRuntime struct {
	nodes map[string]*flowNode
	sweep time.Time
}
type flowNode struct {
	peer       string
	generation int64
	last       time.Time
	processes  []timedRuntime
	rows       map[string]*flowWatch
	issues     map[string]string
	focus      *flowLease
}
type timedRuntime struct {
	spec.FlowRuntime
	At int64 `json:"at"`
}
type flowLease struct {
	session string
	request spec.FlowRequest
	sample  *spec.FlowCapture
}
type flowWatch struct {
	spec.FlowRow
	Seen              int64  `json:"seen"`
	Issue             string `json:"issue,omitempty"`
	Since             int64  `json:"since,omitempty"`
	Changed           int64  `json:"changed,omitempty"`
	LastReply         int64  `json:"last_reply,omitempty"`
	LastUpload        int64  `json:"last_upload,omitempty"`
	pending           string
	started, previous int64
	samples           int
	denied            uint64
}

func flowKeyFor(id, network string) string { return id + "/" + network }
func flowReason(v spec.FlowRow, before spec.FlowRow) string {
	switch {
	case v.ACL > before.ACL:
		return "acl"
	case v.Limited > before.Limited:
		return "limit"
	case v.Capacity > before.Capacity:
		return "capacity"
	case v.Protocol > before.Protocol:
		return "protocol"
	case v.Dial > before.Dial || v.Timeouts > before.Timeouts:
		return "dial"
	case v.Setup > before.Setup:
		return "setup"
	case v.Dropped > before.Dropped:
		return "queue"
	case v.Up > before.Up || v.Empty > before.Empty:
		return "oneway"
	}
	return ""
}
func (w *flowWatch) update(v spec.FlowRow, t time.Time) bool {
	now := t.Unix()
	if w.Epoch != v.Epoch {
		*w = flowWatch{}
	}
	old := w.FlowRow
	w.FlowRow = v
	w.Seen = now
	if v.Up > old.Up {
		w.LastUpload = now
	}
	recheck := false
	if v.ACL > old.ACL {
		w.denied += v.ACL - old.ACL
		if w.denied >= 3 {
			recheck = true
			w.denied = 0
		}
	}
	if v.Down > old.Down {
		w.LastReply = now
		w.pending = ""
		w.samples = 0
		w.Issue = ""
		w.Since = 0
		w.denied = 0
		w.Changed = now
		return recheck
	}
	reason := flowReason(v, old)
	if reason == "" {
		return recheck
	}
	w.Changed = now
	// Idle time or a single long upload is not a run of failed requests.
	if reason == "oneway" && v.Opened == old.Opened && v.Empty == old.Empty && v.UpPackets == old.UpPackets && w.pending == "oneway" {
		return recheck
	}
	if reason != w.pending || now-w.previous > 60 {
		w.started = now
		w.samples = 0
		w.pending = reason
	}
	if now > w.previous {
		w.samples++
	}
	w.previous = now
	if w.samples >= 3 && now-w.started >= 30 {
		w.Issue = reason
		w.Since = w.started
	}
	return recheck
}

func (s *Server) flowExchange(r spec.Report, reply *spec.Reply, peer string, now time.Time) {
	if !slices.Contains(r.Status.Drivers, spec.RouteHealthFeature) {
		return
	}
	reply.Features = append(reply.Features, spec.RouteHealthFeature)
	id := r.Status.ID
	f := &s.flows
	if f.nodes == nil {
		f.nodes = map[string]*flowNode{}
	}
	if !now.Before(f.sweep) {
		for name, state := range f.nodes {
			if now.Sub(state.last) > 15*time.Minute {
				delete(f.nodes, name)
			}
		}
		f.sweep = now.Add(time.Minute)
	}
	n := f.nodes[id]
	if n != nil && n.peer == peer && (r.Applied < n.generation || now.Before(n.last)) {
		return
	}
	if n == nil || n.generation != r.Applied || n.peer != peer {
		n = &flowNode{peer: peer, generation: r.Applied, rows: map[string]*flowWatch{}}
		f.nodes[id] = n
	}
	n.last = now
	if reply.Target != nil || r.Status.Error != "" {
		n.focus = nil
		return
	}
	if q := n.focus; q != nil {
		if now.Unix() >= q.request.Until || !now.Before(s.sessions[q.session]) {
			n.focus = nil
		} else {
			request := q.request
			reply.Flows = &request
		}
	}
	p := r.Flows
	if p == nil || len(p.Rows) > spec.MaxFlowRows {
		return
	}
	if p.Runtime != nil && (len(n.processes) == 0 || now.Unix()-n.processes[len(n.processes)-1].At >= 15) {
		if len(n.processes) >= 60 {
			n.processes = slices.Delete(n.processes, 0, 1)
		}
		n.processes = append(n.processes, timedRuntime{*p.Runtime, now.Unix()})
	}
	if cap, q := p.Capture, n.focus; cap != nil && q != nil && q.request.Ticket != "" && cap.Ticket == q.request.Ticket && s.heartbeat.flowOwner(id, cap.Listener, cap.Network) != nil && (q.sample == nil || cap.At > q.sample.At) && slices.Contains(q.request.Listeners, cap.Listener) &&
		(cap.Network == "tcp" || cap.Network == "udp") && cap.At <= now.Unix()+3 && cap.At >= now.Unix()-60 {
		if a, err := netip.ParseAddr(cap.IP); err == nil && a.Zone() == "" && !a.IsUnspecified() && !a.IsMulticast() {
			q.sample = cap
		}
	}
	// A report can only refer to the reporting peer. Consumers join its
	// listener IDs against the current controller assignment, never user input.
	for _, v := range p.Rows {
		if len(v.ID) == 0 || len(v.ID) > 128 || v.Epoch <= 0 || v.Network != "tcp" && v.Network != "udp" {
			continue
		}
		binding := s.heartbeat.flowOwner(id, v.ID, v.Network)
		if binding == nil {
			continue
		}
		switch v.LastError {
		case "", "acl", "limit", "capacity", "protocol", "dial", "timeout", "setup", "queue", "empty":
		default:
			continue
		}
		k := flowKeyFor(v.ID, v.Network)
		row := n.rows[k]
		if row == nil {
			if len(n.rows) >= 2*spec.MaxServices {
				continue
			}
			row = &flowWatch{}
			n.rows[k] = row
		}
		if staleFlow(row.FlowRow, v) {
			continue
		}
		if row.update(v, now) && binding.Role == "transit" {
			s.ixRecheck(id, now, binding, v.Network)
		}
		if row.Issue != "" {
			if n.issues == nil {
				n.issues = map[string]string{}
			}
			n.issues[k] = row.Issue
		} else {
			delete(n.issues, k)
		}
	}
}

// A retry can arrive after a newer sample. In one worker incarnation only
// gauges and timings may decrease. Reject regressed cumulative counters so
// the next replay cannot synthesize a recovery, failure, or extra traffic.
func staleFlow(old, next spec.FlowRow) bool {
	if old.Epoch != next.Epoch {
		return old.Epoch > next.Epoch
	}
	return next.Up < old.Up || next.Down < old.Down || next.Opened < old.Opened || next.Ready < old.Ready ||
		next.UpPackets < old.UpPackets || next.DownPackets < old.DownPackets || next.Dropped < old.Dropped ||
		next.ACL < old.ACL || next.Limited < old.Limited || next.Capacity < old.Capacity || next.Protocol < old.Protocol ||
		next.Dial < old.Dial || next.Timeouts < old.Timeouts || next.Setup < old.Setup || next.Empty < old.Empty || next.Long < old.Long
}
