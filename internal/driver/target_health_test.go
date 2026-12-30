package driver

import (
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestTargetHealthWindows(t *testing.T) {
	for _, sticky := range []bool{false, true} {
		var s targetHealth
		p := &spec.TargetPool{Strategy: "failover", Addresses: []string{"a", "b"}, ProbeSeconds: 5, FailSeconds: 10, RecoverSeconds: 15, NoFailback: sticky}
		base := time.Unix(10, 0)
		observe := func(i int, ok bool, sec int) { s.update(p, i, ok, base.Add(time.Duration(sec)*time.Second)) }
		want := func(first, mask int, order ...int) {
			t.Helper()
			var v spec.ExitStatus
			s.report(p, &v)
			if v.PreferredTarget != first || int(v.FailedTargets) != mask || !slices.Equal(s.rank(p, []int{0, 1}), order) {
				t.Fatalf("sticky %v, got %+v; want %d/%d %+v", sticky, v, first, mask, order)
			}
		}
		observe(0, false, 0)
		observe(0, false, 5)
		want(1, 0, 0, 1)
		observe(0, true, 9)
		observe(0, false, 12)
		observe(0, false, 20)
		want(1, 0, 0, 1)
		observe(0, false, 22)
		want(2, 1, 1)
		observe(0, true, 25)
		observe(0, true, 100) // suspend resets the continuity window
		observe(0, false, 27) // delayed sample
		observe(0, true, 114)
		want(2, 1, 1)
		observe(0, true, 115)
		if sticky {
			want(2, 0, 1, 0)
		} else {
			want(1, 0, 0, 1)
		}
		observe(1, false, 120)
		observe(1, false, 130)
		want(1, 2, 0)
		observe(0, false, 131)
		observe(0, false, 141)
		want(0, 3)
		observe(1, true, 142)
		observe(1, true, 157)
		want(2, 1, 1)
	}
}

func TestTargetHealthLive(t *testing.T) {
	m := manager(t, Options{})
	primary := taggedTarget(t, 'a')
	standby := taggedTarget(t, 'b')
	unavailable := endpoint(rule(t, "unavailable", primary))
	s := rule(t, "health", unavailable)
	s.Protocol = "tcp"
	s.Targets = &spec.TargetPool{Strategy: "failover", Addresses: []string{unavailable, standby}, ProbeSeconds: 3600}
	apply(t, m, s)
	status := func(first, mask int) func() bool {
		return func() bool {
			x := m.ExitStatus()
			return len(x) == 1 && x[0].CheckedTargets != 0 && x[0].PreferredTarget == first && int(x[0].FailedTargets) == mask
		}
	}
	waitFor(t, status(2, 1), 2*time.Second)
	c := dial(t, "tcp", endpoint(s))
	defer c.Close()
	targetReply(t, c, 'b')
	// A changed policy wakes a pending hour-long timer.
	s.Targets = &spec.TargetPool{Strategy: "failover", Addresses: []string{primary, standby}, ProbeSeconds: 5, KeepSessions: true}
	s.Target = primary
	apply(t, m, s)
	waitFor(t, status(1, 0), 2*time.Second)
	n := dial(t, "tcp", endpoint(s))
	defer n.Close()
	targetReply(t, n, 'a')
	targetReply(t, c, 'b')
	s.Targets = nil
	apply(t, m, s)
	if len(m.ExitStatus()) > 0 {
		t.Fatal("stale probe report")
	}
}

func TestTargetHealthRetention(t *testing.T) {
	for _, kind := range []string{"native", "tls", "mux-tls"} {
		t.Run(kind, func(t *testing.T) {
			a, b, d := taggedTarget(t, 'a'), taggedTarget(t, 'b'), taggedTarget(t, 'd')
			m, e := manager(t, Options{}), manager(t, Options{})
			r, x := tunnelPair(t, "tcp")
			if kind == "native" {
				r = rule(t, "direct", a)
				r.Protocol = "tcp"
			} else {
				x.DrainService = r.ServiceID
				r.Tunnel.Carrier, x.Tunnel.Carrier = kind, kind
			}
			set := func(primary string) {
				r.Target = primary
				r.Targets = &spec.TargetPool{Strategy: "failover", Addresses: []string{primary, b}, KeepSessions: true}
				if kind != "native" {
					exit := *x.Tunnel
					exit.Targets = slices.Clone(r.Targets.Addresses)
					x.Tunnel = &exit
					apply(t, e, x)
				}
				apply(t, m, r)
			}
			set(a)
			c := dial(t, "tcp", endpoint(r))
			defer c.Close()
			targetReply(t, c, 'a')
			set(d)
			targetReply(t, c, 'a')
			n := dial(t, "tcp", endpoint(r))
			defer n.Close()
			targetReply(t, n, 'd')
			if kind != "native" {
				// New relay streams may not use the old grant.
				stale := r
				stale.ID = "stale"
				stale.Target = a
				stale.Targets = nil
				stale.Port = freePort(t)
				apply(t, m, r, stale)
				requireTargetBlocked(t, dial(t, "tcp", endpoint(stale)))
			}
			r.Allow = []string{"192.0.2.0/24"}
			apply(t, m, r)
			requireTargetBlocked(t, c)
		})
	}
}

func TestTargetHealthRejectsInvalidOptions(t *testing.T) {
	p := &spec.TargetPool{Strategy: "failover", ProbeSeconds: 5}
	if p.CheckProbes("udp", "native", false) == nil || p.CheckProbes("tcp", "native", true) == nil {
		t.Fatal("unsupported probes")
	}
	for _, bad := range []spec.TargetPool{{Strategy: "failover", ProbeSeconds: 4}, {Strategy: "random", ProbeSeconds: 5}, {Strategy: "failover", RecoverSeconds: 30}, {Strategy: "failover", ProbeSeconds: 5, FailSeconds: 86401}, {Strategy: "failover", NoFailback: true}} {
		if bad.CheckProbes("tcp", "native", false) == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}
