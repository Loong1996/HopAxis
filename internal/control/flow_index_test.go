package control

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestFlowIndexMatchesColdAndLiveRoutes(t *testing.T) {
	plan := spec.Plan{
		Listeners: []spec.Listener{
			{ID: "a", NodeID: "edge", Role: "entry", Protocol: "both"},
			{ID: "other", NodeID: "second", Role: "entry", Protocol: "both"},
			{ID: "relay", NodeID: "ix", Role: "transit", Protocol: "tcp"},
			{ID: "standby", NodeID: "x", Role: "transit", Protocol: "both"},
			{ID: "eu", NodeID: "exit", Role: "transit", Protocol: "tcp"},
			{ID: "back", NodeID: "entry", Role: "entry", Protocol: "tcp", Strategy: "reverse", Tunnel: &spec.Tunnel{RelayID: "receiver"}},
			{ID: "receiver", NodeID: "entry", Role: "transit", Protocol: "tcp", Strategy: "reverse-accept"},
			{ID: "connector", NodeID: "peer", Role: "transit", Protocol: "tcp", Strategy: "reverse-exit"},
		},
		Routes: []spec.Route{
			{ListenerIDs: []string{"a", "relay"}, Exits: []spec.ExitBranch{{ListenerID: "eu"}}, RelayPaths: []spec.RelayBranch{{ListenerIDs: []string{"a", "standby"}}}},
			{ListenerIDs: []string{"other", "relay"}},
			{ListenerIDs: []string{"back", "connector"}},
		},
	}
	var live, cold heartbeatIndex
	live.indexFlowPlan(plan)
	bytes, err := json.Marshal(snapshot{Plan: plan})
	if err != nil {
		t.Fatal(err)
	}
	var view heartbeatProjection
	if err := json.Unmarshal(bytes, &view); err != nil {
		t.Fatal(err)
	}
	cold.flows = map[string]*flowListener{}
	for i := range view.Plan.Listeners {
		v := &view.Plan.Listeners[i]
		cold.flows[v.ID] = v
	}
	for _, r := range view.Plan.Routes {
		cold.indexFlowRoute(r.ListenerIDs, r.Exits, r.RelayPaths)
	}
	for _, h := range []*heartbeatIndex{&live, &cold} {
		if h.flowOwner("edge", "relay", "tcp") != nil || h.flowOwner("ix", "relay", "udp") != nil {
			t.Fatal("accepted mismatched listener")
		}
		for id, want := range map[string][]string{"eu": {"edge"}, "relay": {"edge", "second"}, "receiver": {"peer"}, "standby": {"edge"}} {
			if !slices.Equal(h.flows[id].from, want) {
				t.Fatalf("%s %v want %v", id, h.flows[id].from, want)
			}
		}
	}
}
func TestFlowDenialLimitedToAssignedPeer(t *testing.T) {
	s := &Server{heartbeat: &heartbeatIndex{}}
	s.heartbeat.indexFlowPlan(spec.Plan{
		Listeners: []spec.Listener{{ID: "a", NodeID: "edge", Role: "entry", Protocol: "tcp"}, {ID: "local", NodeID: "ix", Role: "entry", Protocol: "tcp"}, {ID: "b", NodeID: "ix", Role: "transit", Protocol: "tcp"}},
		Routes:    []spec.Route{{ListenerIDs: []string{"a", "b"}}},
	})
	now := time.Now().UTC()
	check := func(from string) *ixState {
		return &ixState{edge: planner.IXLink{From: from, To: "ix", Protocol: "tcp"}, probeAt: now.Add(time.Minute)}
	}
	target, other := check("edge"), check("unrelated")
	s.ix.byNode = map[string][]*ixState{"ix": {target, other}}
	send := func(id string, gen, epoch int64, acl uint64) {
		v := spec.FlowRow{ID: id, Epoch: epoch, Network: "tcp", ACL: acl}
		p := spec.Report{Applied: gen, Status: spec.NodeStatus{ID: "ix", Drivers: []string{spec.RouteHealthFeature}}, Flows: &spec.FlowReport{Rows: []spec.FlowRow{v}}}
		s.flowExchange(p, &spec.Reply{}, "key", now)
	}
	send("a", 5, 4, 5)
	send("local", 5, 4, 5)
	send("b", 4, 4, 4)
	if target.probeAt.IsZero() || other.probeAt.IsZero() || len(s.flows.nodes["ix"].rows) != 1 {
		t.Fatal("stale, unrelated, or mismatched source triggered check")
	}
	send("b", 5, 5, 4)
	if !target.probeAt.IsZero() || other.probeAt.IsZero() {
		t.Fatal("did not restrict check to the assigned edge")
	}
	send("b", 5, 4, 8)
	send("b", 5, 5, 1)
	if row := s.flows.nodes["ix"].rows["b/tcp"]; row.ACL != 4 || row.Epoch != 5 {
		t.Fatal("lost current snapshot")
	}
}
