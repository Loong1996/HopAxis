package driver

import (
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"net"
	"net/netip"
	"testing"
)

func TestFamilyEntryAndDestination(t *testing.T) {
	m := manager(t, Options{})
	tcp, e := net.ListenTCP("tcp6", &net.TCPAddr{IP: net.IPv6loopback})
	if e != nil {
		t.Skip("no IPv6 loopback")
	}
	a := rule(t, "dual", echo(t))
	a.Bind = "::1"
	a.ListenFamily = "ipv6"
	a.TargetFamily = "ipv4"
	a.Allow = []string{"::1"}
	a.Port = tcp.Addr().(*net.TCPAddr).Port
	tcp.Close()
	_, p, _ := net.SplitHostPort(a.Target)
	a.Target = net.JoinHostPort("localhost", p)
	apply(t, m, a)
	ping(t, endpoint(a), 256)
	for _, change := range []func(*spec.Listener){
		func(v *spec.Listener) { v.ListenFamily = "ipv4" },
		func(v *spec.Listener) { v.TargetFamily = "other" },
		func(v *spec.Listener) { v.Target = "[::1]:443" },
		func(v *spec.Listener) { v.Role = "transit" },
	} {
		b := a
		change(&b)
		if m.Apply(t.Context(), []spec.Listener{b}) == nil {
			t.Fatal("bad listener accepted")
		}
		ping(t, endpoint(a), 48)
	}
}
func TestFamilySelfVerifiesAll(t *testing.T) {
	p := &spec.SelfDialPolicy{Public: true, Ports: []spec.SelfPortRange{{First: 443, Last: 443}}, Domains: []string{"demo.test"}}
	r := &selfAnswers{cname: "a.demo.test.", ips: []netip.Addr{netip.MustParseAddr("45.244.171.3"), netip.MustParseAddr("2606:4700::1")}}
	check := func() (string, error) { return resolveSelfFamily(t.Context(), r, p, "demo.test:443", nil, "ipv6") }
	if s, e := check(); e != nil || s != "[2606:4700::1]:443" {
		t.Fatal(s, e)
	}
	r.ips[0] = netip.MustParseAddr("192.168.1.9")
	if _, e := check(); e == nil {
		t.Fatal("ignored a blocked IPv4 answer")
	}
	r.ips = []netip.Addr{netip.MustParseAddr("45.244.171.3")}
	if _, e := check(); e == nil {
		t.Fatal("missing AAAA failed open")
	}
}
