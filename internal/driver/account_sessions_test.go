package driver

import (
	"context"
	"fmt"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"net/netip"
	"testing"
	"time"
)

func TestAccountSessionRegistry(t *testing.T) {
	var a, b clientRegistry
	admit := func(r *clientRegistry, id, src string, ok bool) *lease {
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		l := &lease{addr: netip.MustParseAddr(src).Unmap(), cancel: cancel}
		g := accountGate{sessions: r, entry: id}
		if g.admit(l) != ok {
			t.Fatal("admission", id, src, ok)
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		return l
	}
	rule := spec.AccountLimit{MaxIPs: 3, Pool: "A"}
	for i := range 10 {
		rule.Entries = append(rule.Entries, fmt.Sprint(i))
	}
	rules := []spec.AccountLimit{rule, {Pool: "B", Entries: []string{"b"}, MaxIPs: 1}}
	a.replace(rules)
	b.replace(rules)
	one := admit(&a, "0", "::ffff:192.0.2.1", true)
	for i := 1; i < 10; i++ {
		admit(&a, fmt.Sprint(i), "192.0.2.1", true)
	}
	two := admit(&a, "1", "2001:db8::2", true)
	admit(&a, "2", "192.0.2.3", true)
	admit(&a, "3", "192.0.2.4", false)
	admit(&b, "3", "192.0.2.4", true)
	admit(&a, "b", "192.0.2.4", true)
	one.payload(false, 1)
	one.payload(true, 1)
	two.payload(false, 1)
	if ips, c, n := a.counts("3"); ips != 3 || c != 12 || n != 1 {
		t.Fatal(ips, c, n)
	}
	two.close()
	admit(&a, "9", "192.0.2.4", true)
	rules[0].MaxConnections = 3
	a.replace(rules)
	if ips, c, n := a.counts("0"); ips != 1 || c != 3 || n != 1 {
		t.Fatal(ips, c, n)
	}
	admit(&a, "5", "192.0.2.1", false)
	one.close()
	admit(&a, "5", "192.0.2.1", true)
	a.replace(nil)
	admit(&a, "5", "192.0.2.5", true)
}
func TestAccountSessionAdmissionDataPlane(t *testing.T) {
	m := manager(t, Options{})
	target := echo(t)
	a, b, c := rule(t, "A", target), rule(t, "B", target), rule(t, "C", target)
	apply(t, m, a, b, c)
	tcp := dial(t, "tcp", endpoint(a))
	defer tcp.Close()
	if e := roundtrip(tcp, []byte("established")); e != nil {
		t.Fatal(e)
	}
	p := []spec.AccountLimit{{Pool: "one", Entries: []string{"A", "B"}, MaxIPs: 1, MaxConnections: 2}}
	m.SetAccountLimits(p)
	udp := dial(t, "udp", endpoint(b))
	defer udp.Close()
	if err := roundtrip(udp, []byte("both")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		r := m.AccountLimitReport().Pools[0]
		return r.IPs == 1 && r.Connections == 2 && r.Confirmed == 2
	}, 2*time.Second)
	reject := dial(t, "tcp", endpoint(b))
	defer reject.Close()
	if roundtrip(reject, []byte("excess")) == nil {
		t.Fatal("bypassed pool via second rule")
	}
	ping(t, endpoint(c), 67)
	tcp.Close()
	waitFor(t, func() bool { return m.AccountLimitReport().Pools[0].Connections == 1 }, 2*time.Second)
	after := dial(t, "tcp", endpoint(b))
	defer after.Close()
	if err := roundtrip(after, []byte("after")); err != nil {
		t.Fatal(err)
	}
	p[0].MaxConnections = 1
	m.SetAccountLimits(p)
	if roundtrip(after, []byte("reduced")) == nil {
		t.Fatal("newer connection was retained after reduction")
	}
	apply(t, m)
	if m.AccountLimitReport().Pools[0].Connections != 0 {
		t.Fatal("shutdown leaked slots")
	}
}
