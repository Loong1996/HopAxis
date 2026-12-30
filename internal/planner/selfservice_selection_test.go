package planner

import (
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestSelfFullWidthHoldAcrossTwoEntries(t *testing.T) {
	c := spec.Catalog{
		Nodes:     []spec.Node{{ID: "a", Name: "A", Address: "192.0.2.1", Pool: "1-65535"}, {ID: "b", Name: "B", Address: "192.0.2.2", Pool: "1-65535"}},
		Templates: []spec.Template{{ID: "tpl", Name: "入口", Protocol: "both", Driver: "native", Allow: []string{"192.0.2.5"}, Paths: []spec.Path{{Entry: "a"}, {Entry: "b"}}}},
	}
	hold, err := SelfPortReservation(c, spec.Plan{}, []string{"tpl"}, "selfservice-a", "sg-a", 1, 65535, 65535, 0)
	if err != nil || hold.First != 1 || hold.Last != 65535 || len(hold.Ports["b"]) != 65535 {
		t.Fatal("missing full-width hold", err)
	}
	plan, err := Build(c, spec.Plan{SelfHolds: map[string]spec.SelfPortHold{"sg-a": hold}})
	if err != nil || len(plan.Listeners) > 0 {
		t.Fatal("hold must be deployable without a listener", err)
	}
	if _, err = SelfPortReservation(c, plan, []string{"tpl"}, "selfservice-b", "sg-b", 1, 65535, 1, 0); err == nil {
		t.Fatal("reused another customer's hold")
	}
	if _, err = SelfPortReservation(c, spec.Plan{}, []string{"tpl"}, "selfservice-b", "sg-b", 1, 65535, 65536, 0); err == nil {
		t.Fatal("accepted an oversized reservation")
	}
}

func TestSelfFixedPortWithoutAutomaticPool(t *testing.T) {
	tpl := spec.Template{ID: "tpl", Protocol: "tcp", Paths: []spec.Path{{Entry: "a"}}}
	c := spec.Catalog{Nodes: []spec.Node{{ID: "a", Address: "192.0.2.1", NAT: []spec.PortMap{{Port: 21001, External: 21006}}}}}
	if !SelfManualPort(c, spec.Plan{}, tpl, "tcp", 21000, 21006, "", "manual", 21001) ||
		SelfManualPort(c, spec.Plan{}, tpl, "tcp", 21000, 21005, "", "manual", 21001) ||
		SelfManualPort(c, spec.Plan{}, tpl, "udp", 21000, 21006, "", "manual", 21001) {
		t.Fatal("wrong manual candidate decision")
	}
	ports, e := SelfCandidatePorts(c, spec.Plan{}, tpl, "tcp", 21000, 21006, "", "manual")
	if e != nil || len(ports) != 0 {
		t.Fatal("automatic allocation requires a pool")
	}
}

func TestSelfCandidatesRespectProtocolAndNAT(t *testing.T) {
	tpl := spec.Template{ID: "tpl", Protocol: "both", Paths: []spec.Path{{Entry: "a"}, {Entry: "b"}}}
	c := spec.Catalog{Nodes: []spec.Node{
		{ID: "a", Address: "192.0.2.1", Pool: "21000-21006", NAT: []spec.PortMap{{Port: 21000, External: 22000}, {Port: 21001, External: 21006}}},
		{ID: "b", Address: "192.0.2.2", Pool: "21000-21006", Excluded: []int{21002}},
	}, Templates: []spec.Template{tpl}}
	plan := spec.Plan{Listeners: []spec.Listener{{NodeID: "b", Port: 21003, Protocol: "tcp", Role: "entry", ServiceID: "ss-before"}},
		SelfHolds: map[string]spec.SelfPortHold{"sg-b": {Ports: map[string][]spec.EntryPort{"a": {{Port: 21004}}}}}}
	for _, tc := range []struct {
		protocol, skip string
		want           []int
	}{
		{"both", "", []int{21001, 21005}}, {"tcp", "", []int{21001, 21005}},
		{"udp", "", []int{21001, 21003, 21005}}, {"tcp", "ss-before", []int{21001, 21003, 21005}},
	} {
		ports, e := SelfCandidatePorts(c, plan, tpl, tc.protocol, 21000, 21006, tc.skip, "sg-a")
		if e != nil || !slices.Equal(ports, tc.want) {
			t.Fatal(tc.protocol, tc.skip, ports, e)
		}
	}
}
