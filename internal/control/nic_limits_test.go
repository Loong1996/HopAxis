package control

import (
	"database/sql"
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestNICLimitRequiresCapabilityAndReportedInterface(t *testing.T) {
	s, _ := fixture(t)
	peer := join(t, s, "a")
	next := spec.Plan{Listeners: []spec.Listener{{ID: "a01", NodeID: "a", Driver: "native",
		NodeLimits: &spec.NodeLimits{Dynamic: &spec.DynamicLimit{Interface: "wan0", TriggerMbps: 80, LimitMbps: 60, ReleaseMbps: 40, TriggerSeconds: 3, ReleaseSeconds: 10}}}}}
	for _, tc := range []struct {
		capable bool
		iface   string
		want    bool
	}{
		{false, "wan0", false},
		{true, "wan1", false},
		{true, "wan0", true},
	} {
		st := spec.NodeStatus{ID: "a", Drivers: []string{"native", "limits-v1"}, Interfaces: []string{tc.iface}}
		if tc.capable {
			st.Drivers = append(st.Drivers, spec.NICLimitFeature)
		}
		reply, err := s.exchange(peer, spec.Report{Status: st})
		if err != nil || !slices.Contains(reply.Features, spec.NICLimitFeature) {
			t.Fatalf("controller feedback support: %v, %v", reply.Features, err)
		}
		var accepted bool
		if err := s.db.Update(func(tx *sql.Tx) error {
			ids, e := required(tx, spec.Plan{}, next)
			accepted = e == nil && slices.Equal(ids, []string{"a"})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if accepted != tc.want {
			t.Fatalf("wrong rollout decision for %+v", tc)
		}
	}
}
