package access

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/geodata"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type fakeDNS struct {
	v4, v6 []string
	e4, e6 error
}

func (f fakeDNS) LookupNetIP(_ context.Context, network, host string) ([]netip.Addr, error) {
	if host != "home.example.test." {
		panic(host)
	}
	values, err := f.v4, f.e4
	if network == "ip6" {
		values, err = f.v6, f.e6
	} else if network != "ip4" {
		panic(network)
	}
	var ips []netip.Addr
	for _, v := range values {
		ips = append(ips, netip.MustParseAddr(v))
	}
	return ips, err
}

func testGroups() []spec.AccessGroup {
	return []spec.AccessGroup{{ID: "home", Name: "家庭宽带", Default: "deny", Rules: []spec.AccessRule{
		{Action: "deny", Sources: []string{"192.0.2.9"}},
		{Action: "allow", Sources: []string{"home.example.test", "203.0.113.0/28"}},
	}}}
}

func TestAccessBothFamiliesLastGood(t *testing.T) {
	const name = "home.example.test"
	now := time.Unix(100, 0)
	state := Cache{name: Record{}}
	record := state[name].Refresh(t.Context(), fakeDNS{v4: []string{"192.0.2.2", "192.0.2.9", "192.0.2.1", "192.0.2.1"}, v6: []string{"2001:db8::2", "2001:db8::1"}}, name, now)
	state[name] = record
	if !slices.Equal(record.IPv4.IPs, []string{"192.0.2.1", "192.0.2.2", "192.0.2.9"}) || len(record.IPv6.IPs) != 2 {
		t.Fatal(record)
	}
	data := func() *spec.AccessDNS { return state.For([]string{name}, 1) }
	rt, err := New(testGroups(), data())
	if err != nil {
		t.Fatal(err)
	}
	assertIP := func(ip string, want bool) {
		t.Helper()
		if d := rt.Match("home", netip.MustParseAddr(ip)); d.Allow != want {
			t.Fatalf("%s got %+v", ip, d)
		}
	}
	for _, v := range []string{"192.0.2.2", "192.0.2.1", "::ffff:192.0.2.1", "2001:db8::1", "2001:db8::2", "203.0.113.15"} {
		assertIP(v, true)
	}
	for _, v := range []string{"192.0.2.9", "203.0.113.16", "2001:db8::3"} {
		assertIP(v, false)
	}
	old := Digest(data())
	for i, f := range []fakeDNS{
		{e4: context.DeadlineExceeded, e6: &net.DNSError{IsNotFound: true}},
		{v4: []string{"0.0.0.0"}, v6: []string{"ff02::1"}},
		{v4: []string{"2001:db8::1"}, v6: []string{"127.0.0.1"}},
		{v4: []string{"192.0.2.99"}, e4: errors.New("partial"), e6: errors.New("unavailable")},
		{},
	} {
		record = record.Refresh(t.Context(), f, name, now.Add(time.Duration(i+1)*24*time.Hour))
		state[name] = record
		if Digest(data()) != old || record.IPv4.Success != 100 || record.IPv6.Success != 100 || record.IPv4.Error == "" || record.IPv6.Error == "" {
			t.Fatal(record)
		}
	}
	record = record.Refresh(t.Context(), fakeDNS{v4: []string{"192.0.2.3"}, e6: context.DeadlineExceeded}, name, now.Add(7*24*time.Hour))
	state[name] = record
	if record.IPv6.Success != 100 || record.IPv4.Success == 100 || Digest(data()) == old {
		t.Fatal(record)
	}
	if err = rt.Store(data(), func() error { return errors.New("full disk") }); err == nil {
		t.Fatal("failed cache commit")
	}
	assertIP("192.0.2.1", true)
	assertIP("192.0.2.3", false)
	if err = rt.Refresh(data()); err != nil {
		t.Fatal(err)
	}
	assertIP("192.0.2.1", false)
	assertIP("192.0.2.3", true)
	assertIP("2001:db8::1", true)
	state[name] = record.Refresh(t.Context(), fakeDNS{v6: []string{"2001:db8::3"}}, name, now.Add(8*24*time.Hour))
	if err = rt.Refresh(data()); err != nil {
		t.Fatal(err)
	}
	assertIP("192.0.2.3", true)
	assertIP("2001:db8::1", false)
	assertIP("2001:db8::3", true)
	bad := data()
	bad.Answers[name] = spec.AccessAnswer{IPv4: []string{"::1"}}
	if err = rt.Refresh(bad); err == nil {
		t.Fatal("malformed family accepted")
	}
	assertIP("2001:db8::3", true)
}

func TestAccessColdDNSAndLimits(t *testing.T) {
	g := testGroups()
	g[0].Rules = g[0].Rules[1:]
	cache := Cache{}
	names := Domains(g)
	if _, e := New(g, nil); e == nil {
		t.Fatal("missing snapshot")
	}
	rt, e := New(g, cache.For(names, 4))
	if e != nil {
		t.Fatal(e)
	}
	if rt.Match("home", netip.MustParseAddr("192.0.2.7")).Allow || !rt.Match("home", netip.MustParseAddr("203.0.113.12")).Allow {
		t.Fatal("unresolved allow")
	}
	g[0].Rules[0].Action = "deny"
	g[0].Default = "allow"
	rt, e = New(g, cache.For(names, 4))
	if e != nil {
		t.Fatal(e)
	}
	if d := rt.Match("home", netip.MustParseAddr("192.0.2.7")); !d.Unresolved || d.Allow {
		t.Fatal(d)
	}
	f := fakeDNS{v4: []string{"192.0.2.7"}}
	r := Record{}.Refresh(t.Context(), f, names[0], time.Now())
	if !r.IPv6.Absent || r.IPv6.Error != "" {
		t.Fatal(r)
	}
	cache[names[0]] = r
	if e = rt.Refresh(cache.For(names, 4)); e != nil {
		t.Fatal(e)
	}
	if !rt.Match("home", netip.MustParseAddr("2001:db8::1")).Allow || rt.Match("home", netip.MustParseAddr("192.0.2.7")).Allow {
		t.Fatal("A only")
	}
	// On the first complete outage there is no known IPv6 to reuse.
	// Unknown deny terms must not turn into a permissive fallback.
	cache[names[0]] = r.Refresh(t.Context(), fakeDNS{e4: context.DeadlineExceeded, e6: context.DeadlineExceeded}, names[0], time.Now())
	if e = rt.Refresh(cache.For(names, 4)); e != nil {
		t.Fatal(e)
	}
	if d := rt.Match("home", netip.MustParseAddr("2001:db8::1")); d.Allow || !d.Unresolved {
		t.Fatal(d)
	}
	for i := range MaxFamily + 1 {
		f.v4 = append(f.v4, fmt.Sprintf("198.51.100.%d", i+1))
	}
	record := r.Refresh(t.Context(), f, names[0], time.Now())
	if !slices.Equal(record.IPv4.IPs, r.IPv4.IPs) || record.IPv4.Error != "overflow" {
		t.Fatal(record)
	}
}

func TestAccessConditionsAndOperators(t *testing.T) {
	for n, key := range map[uint32]string{4134: "telecom", 4809: "telecom", 4837: "unicom", 9929: "unicom", 9808: "mobile", 56040: "mobile", 146788: "broadnet", 4538: "cernet", 23910: "cernet", 13335: "", 0: "", 17442: ""} {
		if OperatorID(n) != key {
			t.Fatal(n, OperatorID(n))
		}
	}
	rules := []spec.AccessRule{
		{Action: "deny", Sources: []string{"223.5.5.5"}},
		{Action: "allow", Regions: []string{"cn-zj", "CN-HB"}, ASNs: []int64{45102}},
		{Action: "allow", Regions: []string{"US"}, ASNs: []int64{15169}},
		{Action: "allow", Regions: []string{"CN"}, Operators: []string{"telecom", "unicom"}},
	}
	g := testGroups()
	g[0].Rules = rules
	rt, e := New(g, nil)
	if e != nil {
		t.Fatal(e)
	}
	for raw, want := range map[string]int{"223.5.5.5": 1, "2400:3200::1": 2, "8.8.8.8": 3, "2001:4860:4860::8888": 0, "192.0.2.1": 0, "240c::6666": 0, "114.114.114.114": 0, "202.96.128.86": 4, "202.106.0.20": 4} {
		ip := netip.MustParseAddr(raw)
		got := rt.Match("home", ip)
		if got.Rule != want || got.Allow != (want > 1) {
			db, _ := geodata.Builtin()
			t.Errorf("%s got %+v meta %+v", raw, got, db.Lookup(ip))
		}
	}
}

func TestAccessCanonicalAndInvalid(t *testing.T) {
	r := testGroups()
	r[0].Rules[1].Sources = []string{"Home.Example.TEST.", "2001:db8:0::1/128", "home.example.test", "192.0.2.3/32"}
	n, e := Normalize(r)
	if e != nil || !slices.Equal(n[0].Rules[1].Sources, []string{"192.0.2.3", "2001:db8::1", "home.example.test"}) || len(r[0].Rules[1].Sources) != 4 {
		t.Fatal(n, e)
	}
	nn, e := Normalize(n)
	if e != nil || !reflect.DeepEqual(n, nn) {
		t.Fatal(e)
	}
	for _, x := range []string{"ftp://bad.org", "a..b", "a.test:53", "*.example.org", "localhost", "192.0.2.1/24", "::ffff:127.0.0.1", "192.0.2.256", "bad.test\\nname", "127.0.0.1:80", "ff02::1", "fe80::1%en0", "0.0.0.0", "::"} {
		g := testGroups()
		g[0].Rules[0].Sources = []string{x}
		if _, e := Normalize(g); e == nil {
			t.Error(x)
		}
	}
	for _, r := range []spec.AccessRule{{Action: "allow"}, {Action: "bad", Sources: []string{"127.0.0.1"}}, {Action: "deny", Regions: []string{"CN-ZZ"}}, {Action: "deny", Operators: []string{"all"}}, {Action: "allow", ASNs: []int64{0}}, {Action: "allow", ASNs: []int64{4294967295}}} {
		g := testGroups()
		g[0].Rules[0] = r
		if _, e := Normalize(g); e == nil {
			t.Error(r)
		}
	}
	if _, e := Normalize(append(testGroups(), testGroups()...)); e == nil {
		t.Error("duplicate group")
	}
}

func TestAccessAtomicRefresh(t *testing.T) {
	g := testGroups()
	name := Domains(g)[0]
	data := func(i int) *spec.AccessDNS {
		return Cache{name: {IPv4: Family{IPs: []string{fmt.Sprintf("192.0.2.%d", i)}}}}.For([]string{name}, 5)
	}
	v, err := New(g, data(1))
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 5000 {
				v.Match("home", netip.MustParseAddr("192.0.2.1"))
			}
		})
	}
	for i := range 150 {
		if e := v.Refresh(data(1 + i%2)); e != nil {
			t.Fatal(e)
		}
	}
	wg.Wait()
}

func BenchmarkAccess(b *testing.B) {
	for _, mode := range []string{"geo", "hosts", "cidr1024"} {
		b.Run(mode, func(b *testing.B) {
			r := spec.AccessRule{Action: "allow"}
			switch mode {
			case "geo":
				r.Operators = []string{"telecom", "unicom"}
				r.Regions = []string{"CN-GD", "CN-BJ"}
			case "hosts":
				r.Sources = []string{"202.96.128.86"}
			case "cidr1024":
				for i := range 1024 {
					r.Sources = append(r.Sources, fmt.Sprintf("10.%d.%d.0/24", i/256, i%256))
				}
			}
			rt, e := New([]spec.AccessGroup{{ID: "g", Name: "入口", Default: "deny", Rules: []spec.AccessRule{r}}}, nil)
			if e != nil {
				b.Fatal(e)
			}
			ip := netip.MustParseAddr("202.96.128.86")
			b.ReportAllocs()
			for b.Loop() {
				rt.Match("g", ip)
			}
		})
	}
}

func TestAccessDisjointRanges(t *testing.T) {
	input := []string{"10.0.0.2/31", "10.0.0.0/8", "10.0.0.0/24", "1.1.1.0/24", "192.168.9.0/24", "8.8.8.8/32", "192.168.2.0/23", "2001:db8:1::/48", "2001:db8::/32", "fc00::/7"}
	var want []netip.Prefix
	for _, p := range input {
		want = append(want, netip.MustParsePrefix(p))
	}
	r := rule{nets: disjoint(slices.Clone(want))}
	for _, s := range []string{"0.0.0.1", "1.1.1.0", "1.1.1.255", "1.1.2.0", "8.8.8.8", "8.8.8.9", "9.255.255.255", "10.255.255.255", "11.0.0.0", "192.168.3.225", "192.168.4.0", "192.168.9.99", "::1", "2001:db8:1:1::1", "2001:db8:2::1", "2001:db9::1", "fd00::123", "fe80::1"} {
		ip := netip.MustParseAddr(s)
		if r.contains(ip) != slices.ContainsFunc(want, func(p netip.Prefix) bool { return p.Contains(ip) }) {
			t.Fatal(s)
		}
	}
}
