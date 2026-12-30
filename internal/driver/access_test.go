package driver

import (
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/access"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestAccessHotSwap(t *testing.T) {
	m := manager(t, Options{})
	l := rule(t, "policy", echo(t))
	l.Allow = nil
	g := spec.AccessGroup{ID: "acl", Name: "ACL", Default: "deny", Rules: []spec.AccessRule{{Action: "allow", Sources: []string{"client.example.test"}}}}
	l.AccessGroup, l.AccessRevision = g.ID, access.Revision(g)
	listeners := []spec.Listener{l}
	snap := func(ip string) *spec.AccessDNS {
		return access.Cache{"client.example.test": {IPv4: access.Family{IPs: []string{ip}}}}.For([]string{"client.example.test"}, 2)
	}
	r, err := access.New([]spec.AccessGroup{g}, snap("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Apply(t.Context(), listeners) == nil {
		t.Fatal("missing policy accepted")
	}
	if err = m.ApplyAccess(t.Context(), listeners, r); err != nil {
		t.Fatal(err)
	}
	check := func(allowed bool) {
		t.Helper()
		for _, network := range []string{"tcp4", "udp4"} {
			c := dial(t, network, endpoint(l))
			c.SetDeadline(time.Now().Add(time.Second))
			err := roundtrip(c, []byte("policy"))
			c.Close()
			if (err == nil) != allowed {
				t.Fatal(network, allowed, err)
			}
		}
	}
	check(true)
	live := dial(t, "tcp4", endpoint(l))
	defer live.Close()
	if roundtrip(live, []byte("existing")) != nil {
		t.Fatal("old session")
	}
	if err = r.Refresh(snap("127.0.0.2")); err != nil {
		t.Fatal(err)
	}
	check(false)
	if e := roundtrip(live, []byte("same")); e != nil {
		t.Fatal("DNS refresh disconnected active session", e)
	}
	if err = r.Refresh(snap("127.0.0.1")); err != nil {
		t.Fatal(err)
	}
	check(true)
	invalid := l
	invalid.Allow = []string{"0.0.0.0/0"}
	if m.ApplyAccess(t.Context(), []spec.Listener{invalid}, r) == nil {
		t.Fatal("accepted mixed mode")
	}
	invalid = l
	invalid.AccessRevision = "different"
	if m.ApplyAccess(t.Context(), []spec.Listener{invalid}, r) == nil {
		t.Fatal("accepted mismatched ruleset")
	}
	check(true)
}

// A UDP destination may keep sending replies even if the peer sends no more
// requests. Once a refreshed allowlist drops the peer, retire its session.
func TestAccessUDPRevokedBetweenRequestAndReply(t *testing.T) {
	m := manager(t, Options{})
	tcp, dst := localPair(t)
	defer tcp.Close()
	defer dst.Close()
	l := rule(t, "refresh", dst.LocalAddr().String())
	l.Protocol, l.Allow = "udp", nil
	group := spec.AccessGroup{ID: "acl", Name: "ACL", Default: "deny", Rules: []spec.AccessRule{{Action: "allow", Sources: []string{"client.example.test"}}}}
	l.AccessGroup, l.AccessRevision = group.ID, access.Revision(group)
	snapshot := func(ip string) *spec.AccessDNS {
		return access.Cache{"client.example.test": {IPv4: access.Family{IPs: []string{ip}}}}.For([]string{"client.example.test"}, 2)
	}
	r, err := access.New([]spec.AccessGroup{group}, snapshot("127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	if err = m.ApplyAccess(t.Context(), []spec.Listener{l}, r); err != nil {
		t.Fatal(err)
	}
	client := dial(t, "udp4", endpoint(l))
	defer client.Close()
	if _, err = client.Write([]byte("pending")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	dst.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, from, err := dst.ReadFromUDP(buf)
	if err != nil || string(buf[:n]) != "pending" {
		t.Fatal(n, err)
	}
	if err = r.Refresh(snapshot("127.0.0.2")); err != nil {
		t.Fatal(err)
	}
	if _, err = dst.WriteToUDP([]byte("late reply"), from); err != nil {
		t.Fatal(err)
	}
	client.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
	if n, err = client.Read(buf); !os.IsTimeout(err) {
		t.Fatalf("reply after revocation: %q %v", buf[:n], err)
	}
	waitFor(t, func() bool { return len(m.slots.udp) == 0 && m.slots.queued.Load() == 0 }, time.Second)
	if stats := m.Stats(); len(stats) != 1 || stats[0].TX != 0 || stats[0].RX != 7 {
		t.Fatal(stats)
	}
}

func TestAccessTrustedProxyAndIPv6(t *testing.T) {
	m := manager(t, Options{})
	g := spec.AccessGroup{ID: "proxies", Name: "代理后来源", Default: "deny", Rules: []spec.AccessRule{{Action: "allow", Sources: []string{"2001:db8:99::/48"}}}}
	r, err := access.New([]spec.AccessGroup{g}, nil)
	if err != nil {
		t.Fatal(err)
	}
	l := rule(t, "proxy", echo(t))
	l.Allow = nil
	l.Protocol = "tcp"
	l.Transport = &spec.Transport{ProxyReceive: true, ProxyTrusted: []string{"127.0.0.1/32"}}
	l.AccessGroup, l.AccessRevision = g.ID, access.Revision(g)
	if err = m.ApplyAccess(t.Context(), []spec.Listener{l}, r); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"2001:db8:99::1", "2001:db8:88::1"} {
		c := dial(t, "tcp4", endpoint(l))
		_, err = c.Write([]byte("PROXY TCP6 " + host + " 2001:db8::10 31211 443\r\n"))
		if err == nil {
			err = roundtrip(c, []byte("echo"))
		}
		c.Close()
		if (err == nil) != (host == "2001:db8:99::1") {
			t.Fatal(host, err)
		}
	}
	v6, e := net.Listen("tcp6", "[::1]:0")
	if e != nil {
		t.Skip(e)
	}
	port := v6.Addr().(*net.TCPAddr).Port
	v6.Close()
	g.Rules[0].Sources = []string{"::1"}
	v, err := access.New([]spec.AccessGroup{g}, nil)
	if err != nil {
		t.Fatal(err)
	}
	l.Bind, l.Port, l.AccessRevision, l.Transport = "::1", port, access.Revision(g), nil
	if err = m.ApplyAccess(t.Context(), []spec.Listener{l}, v); err != nil {
		t.Fatal(err)
	}
	c := dial(t, "tcp6", endpoint(l))
	defer c.Close()
	if err = roundtrip(c, []byte("ip6")); err != nil {
		t.Fatal(err)
	}
	if v.Match(g.ID, netip.MustParseAddr("127.0.0.1")).Allow {
		t.Fatal("unexpected v4 pass")
	}
}

func TestAccessFinalHopDNS(t *testing.T) {
	g := spec.AccessGroup{ID: "g", Name: "区域落地", Default: "deny", Rules: []spec.AccessRule{{Action: "allow", Regions: []string{"CN-ZJ"}, ASNs: []int64{45102}}}}
	p := &spec.SelfDialPolicy{AccessGroup: "g", AccessRevision: access.Revision(g), Ports: []spec.SelfPortRange{{First: 443, Last: 443}}, Domains: []string{"customer.example"}}
	rt, err := access.New([]spec.AccessGroup{g}, nil)
	if err != nil || p.Validate() != nil {
		t.Fatal("target group", err, p)
	}
	answers := &selfAnswers{cname: "service.customer.example.", ips: []netip.Addr{netip.MustParseAddr("223.5.5.5"), netip.MustParseAddr("2400:3200::1")}}
	resolve := func(target string) (string, error) { return resolveSelfAccess(t.Context(), answers, p, target, rt) }
	if got, e := resolve("service.customer.example:443"); got != "223.5.5.5:443" || e != nil {
		t.Fatal(got, e)
	}
	for _, bad := range []string{"8.8.8.8", "127.0.0.1", "::1", "10.0.0.1", "240c::6666"} {
		answers.ips[1] = netip.MustParseAddr(bad)
		if _, e := resolve("service.customer.example:443"); e == nil {
			t.Fatal("mixed DNS set accepted", bad)
		}
		if _, e := resolve(net.JoinHostPort(bad, "443")); e == nil {
			t.Fatal("literal accepted", bad)
		}
	}
	answers.ips = nil
	if _, e := resolve("service.customer.example:443"); e == nil {
		t.Fatal("stale destination dial")
	}
	if _, e := resolve("223.5.5.5:80"); e == nil {
		t.Fatal("unexpected port")
	}
	if _, e := resolveSelfDestination(t.Context(), answers, p, "223.5.5.5:443"); e == nil {
		t.Fatal("no group runtime")
	}
	p.Public = true
	if p.Validate() == nil {
		t.Fatal("mixed group and public")
	}
	p.Public = false
	cfg := spec.Listener{SelfTargets: p, Driver: "native", ID: "v", Role: "entry", ServiceID: "self", Bind: "127.0.0.1", Protocol: "tcp", Port: freePort(t), Allow: []string{"127.0.0.1/32"}, Target: "223.5.5.5:443"}
	m := manager(t, Options{})
	if e := m.Apply(t.Context(), []spec.Listener{cfg}); e == nil {
		t.Fatal("old runtime bypass")
	}
	if e := m.ApplyAccess(t.Context(), []spec.Listener{cfg}, rt); e != nil {
		t.Fatal(e)
	}
}

func TestAccessFirstRuleOnCombinedEntry(t *testing.T) {
	g := spec.AccessGroup{ID: "users", Name: "入口", Default: "deny", Rules: []spec.AccessRule{{Action: "allow", Sources: []string{"127.0.0.1"}}}}
	h := spec.AccessGroup{ID: "egress", Name: "落地", Default: "deny", Rules: []spec.AccessRule{{Action: "allow", Sources: []string{"223.5.5.5"}}}}
	groups := []spec.AccessGroup{g, h}
	r, e := access.New(groups, nil)
	if e != nil {
		t.Fatal(e)
	}
	l := rule(t, "combined", "223.5.5.5:443")
	l.Allow = nil
	l.AccessGroup, l.AccessRevision = g.ID, access.Revision(g)
	l.SelfTargets = &spec.SelfDialPolicy{AccessGroup: h.ID, AccessRevision: access.Revision(h), Ports: []spec.SelfPortRange{{First: 443, Last: 443}}}
	assigned, e := access.Assigned(groups, []spec.Listener{l})
	if e != nil || len(assigned) != 2 {
		t.Fatal(e)
	}
	m := manager(t, Options{})
	c, e := m.prepareAccess(l, r)
	if e != nil {
		t.Fatal(e)
	}
	if !c.accepts(netip.MustParseAddr("127.0.0.1")) || c.accepts(netip.MustParseAddr("223.5.5.5")) {
		t.Fatal("incorrect source policy")
	}
	if _, e = resolveSelfAccess(t.Context(), nil, l.SelfTargets, l.Target, c.targetAccess); e != nil {
		t.Fatal(e)
	}
	if _, e = resolveSelfAccess(t.Context(), nil, l.SelfTargets, "8.8.8.8:443", c.targetAccess); e == nil {
		t.Fatal("unexpected destination")
	}
}
