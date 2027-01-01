package control

import (
	"encoding/hex"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Only a committed adjacent hop can be selected. The transport is completely
// independent of a user destination, HTTP forwarder or management relay.
type ixFlight struct {
	measurement      chan bool
	link             *ixState
	epoch            uint64
	fromKey, toKey   string
	send, receive    spec.IXCommand
	ready            bool
	sender, receiver *spec.IXReport
}

func (s *Server) startIX(cur snapshot, link *ixState, from, to spec.NodeStatus, now time.Time) bool {
	x, e := &s.ix, link.edge
	dst, ok := getNode(cur.Catalog, e.To)
	if !ok || !slices.Contains(from.Drivers, spec.IXFeature) || !slices.Contains(to.Drivers, spec.IXFeature) {
		link.issue = "legacy"
		return false
	}
	fromKey, err := streamPeerID(s.db, e.From)
	if err != nil {
		return false
	}
	toKey, err := streamPeerID(s.db, e.To)
	if err != nil {
		return false
	}
	index := link.lane()
	lane := &link.lanes[index]
	proto := []string{"tcp", "udp"}[index]
	local, external := planner.IXProbePort(dst, cur.Plan, proto, lane.Failures%16)
	lane.Port, lane.External = local, external
	if local == 0 {
		link.scheduleLane(index, "no_port", now)
		return false
	}
	check := spec.Plan{Listeners: []spec.Listener{{NodeID: e.To, Bind: e.Bind, Port: local, Role: "transit", Protocol: proto}}}
	if guardManagementListeners(s.db, check) != nil {
		link.scheduleLane(index, "no_port", now)
		return false
	}
	fam := "4"
	if strings.Contains(e.Bind, ":") {
		fam = "6"
	}
	r := spec.IXCommand{ID: identity.Random(), Expires: now.Add(32 * time.Second), Network: proto + fam, Receive: true, Host: e.Bind, Port: local}
	d := spec.IXCommand{ID: r.ID, Expires: r.Expires, Network: r.Network, Host: e.Host, Port: external}
	for range spec.IXSamples {
		token := identity.Hash(identity.Random())
		d.Tickets = append(d.Tickets, token)
		r.Tickets = append(r.Tickets, identity.Hash(token))
	}
	f := &ixFlight{link: link, epoch: x.epoch.Load(), fromKey: fromKey, toKey: toKey, receive: r, send: d}
	x.busy[e.From], x.busy[e.To] = f, f
	link.issue, lane.Issue = "probing", "probing"
	s.wakeNode(e.To)
	return true
}

func (s *Server) finishIX(f *ixFlight, success bool, now time.Time) {
	x, link := &s.ix, f.link
	e := link.edge
	if x.busy[e.From] != f {
		return
	}
	delete(x.busy, e.From)
	delete(x.busy, e.To)
	s.wakeNode(e.To)
	s.wakeNode(e.From)
	if f.measurement != nil {
		// An operator's connectivity check cannot expand or refresh ingress ACLs.
		current := x.links[e.Key]
		ok := success && current != nil && len(f.sender.Destinations) == spec.IXSamples
		if ok {
			current.lanes[laneIndex(f.receive.Network)].proof = f.proof(now)
		}
		f.measurement <- ok
		return
	}
	if success {
		link.want.observe(f.receive.Network, f.fromKey, f.toKey, f.receiver.Sources, now)
		link.lanes[laneIndex(f.receive.Network)].proof = f.proof(now)
		link.scheduleLane(laneIndex(f.receive.Network), "", now)
	} else {
		link.scheduleLane(laneIndex(f.receive.Network), "unreachable", now)
	}
	x.signal(false)
}

func (f *ixFlight) proof(now time.Time) ixProof {
	return ixProof{at: now, from: f.fromKey, to: f.toKey, id: f.receive.ID, port: f.receive.Port, external: f.send.Port, addresses: slices.Clone(f.sender.Destinations), peers: slices.Clone(f.receiver.Sources)}
}

func validIXResult(v *spec.IXReport, e planner.IXLink, receive bool) bool {
	if len(v.Proofs) != spec.IXSamples || receive && len(v.Sources) != spec.IXSamples || !receive && len(v.Sources) != 0 {
		return false
	}
	for i, proof := range v.Proofs {
		if len(proof) != 64 || slices.Contains(v.Proofs[:i], proof) {
			return false
		}
		if _, err := hex.DecodeString(proof); err != nil {
			return false
		}
	}
	if len(v.Destinations) > 0 {
		if receive || len(v.Destinations) != spec.IXSamples {
			return false
		}
		single, err := netip.ParseAddr(e.Host)
		for _, raw := range v.Destinations {
			a, parseErr := netip.ParseAddr(raw)
			if parseErr != nil || !validIXAddress(a, e) || a.String() != raw || err == nil && a != single {
				return false
			}
		}
	}
	for _, raw := range v.Sources {
		a, err := netip.ParseAddr(raw)
		if err != nil || !validIXAddress(a, e) || a.String() != raw {
			return false
		}
	}
	return true
}

func (s *Server) ixExchange(r spec.Report, reply *spec.Reply, peer string, now time.Time) {
	s.ixContactStatus(r.Status, now)
	if slices.Contains(r.Status.Drivers, spec.PathProbeFeature) {
		reply.Features = append(reply.Features, spec.PathProbeFeature)
	}
	capable := slices.Contains(r.Status.Drivers, spec.IXFeature)
	if capable {
		reply.Features = append(reply.Features, spec.IXFeature)
	}
	x, id := &s.ix, r.Status.ID
	f := x.busy[id]
	if f == nil {
		return
	}
	e := f.link.edge
	receiving := id == e.To
	if !capable || f.epoch != x.epoch.Load() || !now.Before(f.receive.Expires) ||
		receiving && peer != f.toKey || !receiving && peer != f.fromKey || r.Status.Error != "" ||
		reply.Target != nil || reply.Maintenance != nil || reply.Probe != nil || reply.Carrier != nil || reply.Kernels != nil && reply.Kernels.Task != nil {
		s.finishIX(f, false, now)
		return
	}
	if !receiving && !f.ready {
		return
	}
	if v := r.IX; v != nil && v.ID == f.receive.ID {
		switch {
		case v.Phase == "ready" && receiving:
			if !f.ready {
				f.ready = true
				s.wakeNode(e.From)
			}
		case v.Phase == "done" && f.ready && validIXResult(v, e, receiving):
			if receiving {
				f.receiver = v
			} else {
				f.sender = v
			}
			if f.receiver != nil && f.sender != nil {
				s.finishIX(f, slices.Equal(f.sender.Proofs, f.receiver.Proofs), now)
			}
			return
		default:
			s.finishIX(f, false, now)
			return
		}
	}
	cmd := f.send
	if receiving {
		cmd = f.receive
	}
	if receiving && f.receiver != nil || !receiving && f.sender != nil {
		return
	}
	cmd.Generation = r.Applied
	reply.IX = &cmd
}
