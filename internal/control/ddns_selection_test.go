package control

import (
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/dnsupdate"
)

func TestDNSSameMemberWindows(t *testing.T) {
	t0 := time.Now().UTC()
	v4, v6 := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("2001:db8::1")
	rows := []dnsSource{
		{node: "a", signature: "a1", bind: netip.IPv4Unspecified(), ips: []netip.Addr{v4, v6}},
		{node: "b", signature: "b1", bind: netip.IPv6Unspecified(), ips: []netip.Addr{v4, v6}},
	}
	x := dnsState{Rule: dnsupdate.Rule{Family: "A+AAAA", SameMember: true, FailSeconds: 60, RecoverSeconds: 60}, Results: map[string]dnsFamily{}}
	step := func(second int, want string) {
		t.Helper()
		now := t0.Add(time.Duration(second) * time.Second)
		c := x.selectDNS(rows, now)
		if c.member.node != want {
			t.Fatalf("at %d want node %s, got %+v with %+v", second, want, c, x)
		}
		for _, f := range x.Rule.Families() {
			next := c.next[f]
			expect := want == "a" && f == "A" || want == "b" && f == "AAAA"
			if (len(next) == 1) != expect || len(next) > 1 || len(next) > 0 && next[0].Node != want {
				t.Fatalf("mixed families at %d: %+v", second, c)
			}
			v := x.Results[f]
			if v.healthy(next) {
				x.ActiveMember = c.member.node
				v.Published = next
				x.Results[f] = v
			}
		}
		x.Checked = now
	}
	step(0, "")
	step(59, "")
	step(60, "a")
	rows[0].reason = "probe expired"
	step(70, "a")
	step(129, "a")
	step(130, "b")
	rows[0].reason = ""
	step(131, "b")
	step(190, "b")
	x.Rule.NoFailback = true
	step(191, "b")
	x.Rule.NoFailback = false
	step(192, "a")
	rows[0].reason, rows[0].hard = "quota", true
	step(193, "b")
	rows[0].reason, rows[0].hard = "", false
	step(194, "b")
	rows[1].signature = "b2"
	step(195, "")
	step(254, "a")
	step(450, "")
	step(510, "a")
	step(400, "")
}

func TestDNSAllAddressesWindows(t *testing.T) {
	t0 := time.Now().UTC()
	a, b, c := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2"), netip.MustParseAddr("192.0.2.3")
	v6 := netip.MustParseAddr("2001:db8::1")
	rows := []dnsSource{
		{node: "a", signature: "a1", bind: netip.IPv4Unspecified(), ips: []netip.Addr{a, b, v6, netip.MustParseAddr("10.0.0.3")}},
		{node: "b", signature: "b1", bind: netip.IPv4Unspecified(), ips: []netip.Addr{b, c}},
	}
	x := dnsState{Rule: dnsupdate.Rule{Family: "A+AAAA", SameMember: true, MaxAnswers: 3, AllAddresses: true, FailSeconds: 60, RecoverSeconds: 60}, Results: map[string]dnsFamily{}}
	step := func(second int, want ...netip.Addr) {
		t.Helper()
		now := t0.Add(time.Duration(second) * time.Second)
		choice := x.selectDNS(rows, now)
		f := x.Results["A"]
		next := choice.next["A"]
		if !slices.Equal(answerIPs(next), want) || len(choice.next["AAAA"]) > 0 {
			t.Fatalf("at %d wanted %v, got %+v, %+v", second, want, choice, f)
		}
		if f.healthy(next) {
			x.ActiveMember = choice.member.node
			f.Published = next
			x.Results["A"] = f
		}
		x.Checked = now
	}
	step(0)
	step(60, a, b)
	rows[0].ips = []netip.Addr{b, c}
	step(70, b, a)
	step(129, b, a)
	step(130, b, c)
	rows[0].ips = []netip.Addr{a, b, c}
	step(140, b, c)
	step(200, a, b, c)
	x.Rule.MaxAnswers = 2
	step(201, a, b)
	x.Rule.NoFailback = true
	rows[0].reason = "offline"
	step(210, a, b)
	step(270, b, c)
	rows[0].reason = ""
	step(271, b, c)
	step(331, b, c)
	x.Rule.NoFailback = false
	step(332, a, b)
	x.Rule.SameMember = false
	x.Rule.MaxAnswers = 3
	rows[0].ips = []netip.Addr{b, a}
	step(430, b, a, c)
}

func TestDNSSameMemberDualSelection(t *testing.T) {
	// A source with both verified families is eligible for both records. A
	// source that merely has a second NIC but a single bind is not.
	v4, v6 := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("2001:db8::1")
	rows := []dnsSource{{node: "a", ips: []netip.Addr{v4, v6}}, {node: "b", ips: []netip.Addr{v6}}}
	x := dnsState{Rule: dnsupdate.Rule{Family: "A+AAAA", SameMember: true}, Results: map[string]dnsFamily{}}
	c := x.selectDNS(rows, time.Now().UTC())
	if c.member.node != "a" || len(c.next["A"]) != 1 || len(c.next["AAAA"]) != 1 || c.next["AAAA"][0].Node != "a" {
		t.Fatal(c)
	}
	rows[0].ips = []netip.Addr{v4}
	c = x.selectDNS(rows, time.Now().UTC())
	if len(c.next["AAAA"]) > 0 || c.member.missingListener("AAAA") {
		t.Fatal("missing sample authorized clearing", c)
	}
}
