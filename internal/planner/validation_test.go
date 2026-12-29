package planner

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPortRangesAndNormalization(t *testing.T) {
	for _, part := range []string{"65536", "-1", "1,", "0-55", "1-2-3", "2-1", " ", "0", "1.2", "+1", "1--2", "1:3"} {
		if _, err := parsePool(part); err == nil {
			t.Errorf("invalid range accepted: %q", part)
		}
	}
	ranges, err := parsePool("65534 - 65535, 101-103,100, 1,102,105,104")
	if err != nil || !slices.Equal(ranges, pool{{1, 1}, {100, 105}, {65534, 65535}}) {
		t.Fatalf("unexpected ranges %v %v", ranges, err)
	}
	for start, want := range map[int]int{1: 1, 2: 100, 100: 100, 105: 105, 106: 65534, 65535: 65535, 65536: 0} {
		if got := ranges.next(start); got != want {
			t.Errorf("next(%d)=%d, expected %d", start, got, want)
		}
	}
	if _, err := parsePool(""); err != nil {
		t.Error(err)
	}
	for _, target := range []string{
		"0.0.0.0:443", "[::]:443", "[::ffff:192.0.2.10]:80", "[fe80::1%eth0]:80", "224.0.0.1:80",
		"255.255.255.255:80", "999.0.0.1:443", "a_b:53", "-bad:443", "bad-:80", "a..test:443",
		"bad:0", "no-port", "x:65536", "https://example.org:443", "a:b:c", "a: 5", "x.y:22\n", "u@x:22",
		strings.Repeat("a", 64) + ".example.org:80", "*.example.org:443", "example.com:443?tag",
	} {
		if _, err := endpoint(target); err == nil {
			t.Errorf("invalid endpoint accepted: %q", target)
		}
	}
	for input, expected := range map[string]string{"[2001:0db8::1]:443": "[2001:db8::1]:443", "server:22": "server:22", "EXAMPLE.org.:080": "example.org:80"} {
		if got, err := endpoint(input); got != expected || err != nil {
			t.Errorf("%q → %q, %v", input, got, err)
		}
	}
}

func TestAddressFamiliesAndCIDR(t *testing.T) {
	c := south()
	c.Templates[0].Paths = c.Templates[0].Paths[:1]
	c.Nodes[0].Address = "2001:db8::1"
	c.Nodes[0].EgressIP = ""
	c.Nodes[3].Address = "2001:db8:1::1"
	c.Nodes[3].NAT = []spec.PortMap{{Port: 23007, External: 23009}}
	reject(t, c, "地址族")
	c.Templates[0].Allow = []string{"::/0", "0.0.0.0/0"}
	p := must(t, c)
	a, x := get(t, p, "A", 10001), get(t, p, "x", 23007)
	if a.Bind != "::" || x.Bind != "::" || a.Target != "[2001:db8:1::1]:23009" ||
		p.Routes[0].Endpoint != "[2001:db8::1]:10001" || !slices.Equal(x.Allow, []string{"2001:db8::1/128"}) {
		t.Fatal(p)
	}
	c.Nodes[0].EgressIP = "10.0.0.1"
	reject(t, c, "地址族")
	c = direct()
	for _, bad := range []string{"", "192.0.2.1/24", "::ffff:10.0.0.1", "0.0.0.0", "foo.example.org", "192.0.2.1\n", "224.0.0.1", "10.0.0.0/33"} {
		c.Templates[0].Allow = []string{bad}
		reject(t, c, "来源")
	}
}

func TestReservationsByProtocol(t *testing.T) {
	c := direct()
	c.Nodes[0].Pool = ""
	c.Templates[0].Protocol = "tcp"
	udp := c.Templates[0]
	udp.ID = "udp"
	udp.Protocol = "udp"
	c.Templates = append(c.Templates, udp)
	c.Services = append(c.Services, spec.Service{ID: "dns", TemplateID: "udp", Port: 10001, Target: "resolver:53"})
	p := must(t, c)
	if len(p.Listeners) != 2 {
		t.Fatal(p)
	}
	c.Templates[0].Protocol = "both"
	reject(t, c, "占用")
	c.Services[1].Port = 0
	reject(t, c, "缺少自动分配")
	c.Services[1].Port = 50000
	c.Nodes[0].NAT = []spec.PortMap{{Port: 10001, External: 50000}}
	reject(t, c, "NAT")
}

func TestPublicBindingsCannotOverlap(t *testing.T) {
	c := south()
	c.Nodes[1].Address = "A.EXAMPLE.NET."
	c.Nodes[1].EgressIP = "192.0.2.11"
	reject(t, c, "多个入口共用对外地址")
	c.Nodes[1].NAT = []spec.PortMap{{Port: 10001, External: 23007}}
	p := must(t, c)
	if p.Routes[1].Endpoint != "a.example.net:23007" {
		t.Fatal(p.Routes)
	}
	c.Nodes[3].Address = "a.example.net"
	c.Nodes[3].Pool = "23007"
	reject(t, c, "无可用")
}

func TestAutomaticAllocationSkipsOtherNodeExternalEndpoint(t *testing.T) {
	c := south()
	c.Nodes[3].Address = c.Nodes[0].Address
	c.Nodes[0].NAT = []spec.PortMap{{Port: 10001, External: 23007}}
	p := must(t, c)
	if get(t, p, "A", 10001).Target != "a.example.net:23011" {
		t.Fatal(p)
	}
	c.Nodes[3].Pool = "23007"
	reject(t, c, "无可用")
	c.Nodes[3].Pool = "23007,23009"
	c.Nodes[3].Excluded = []int{23007}
	if get(t, must(t, c, p), "A", 10001).Target != "a.example.net:23009" {
		t.Fatal("excluded incumbent was retained")
	}
}

func TestLimitsMeterAndDriver(t *testing.T) {
	c := south()
	c.Services[0].WarnBytes = 1 << 40
	reject(t, c, "预警")
	c.Templates[0].Meter = true
	c.Templates[0].TransitMeter = true
	before := must(t, c)
	c.Services[0].UpMbps = 100
	c.Services[0].DownMbps = 200
	c.Nodes[0].UpMbps = 300
	c.Nodes[0].DownMbps = 400
	c.Nodes[3].UpMbps = 500
	c.Nodes[3].DownMbps = 600
	p := must(t, c, before)
	if !strings.Contains(strings.Join(p.Changes, " "), "限速") {
		t.Fatal(p.Changes)
	}
	a, x := get(t, p, "A", 10001), get(t, p, "x", 23007)
	if a.UpMbps != 100 || a.DownMbps != 200 || a.NodeUpMbps != 300 || a.NodeDownMbps != 400 || !a.Meter {
		t.Fatal(a)
	}
	if x.UpMbps != 0 || x.DownMbps != 0 || x.NodeUpMbps != 500 || x.NodeDownMbps != 600 || !x.Meter {
		t.Fatal(x)
	}
	if x.ID != get(t, before, "x", 23007).ID {
		t.Fatal("limit change renumbered transit")
	}
	c.Nodes[2].DownMbps = 1_000_001
	reject(t, c, "限速")
	c.Nodes[2].DownMbps = 1_000_000
	c.Services[0].UpMbps = -1
	reject(t, c, "限速")
}

func TestNFTSupportedSubset(t *testing.T) {
	c := direct()
	c.Templates[0].Driver = "nftables"
	reject(t, c, "绑定具体")
	c.Nodes[0].Bind = "192.0.2.10"
	reject(t, c, "固定 IPv4")
	c.Services[0].Target = "198.51.100.10:443"
	if get(t, must(t, c), "A", 10001).Driver != "nftables" {
		t.Fatal("driver changed")
	}
	c.Services[0].UpMbps = 900
	reject(t, c, "限速")
	c.Services[0].UpMbps = 0
	c.Nodes[0].DownMbps = 100
	reject(t, c, "限速")
	c.Nodes[0].DownMbps = 0
	c.Templates[0].Meter, c.Templates[0].TransitMeter = true, true
	c.Services[0].WarnBytes = 50000
	if !get(t, must(t, c), "A", 10001).Meter {
		t.Fatal("nftables entry meter missing")
	}
	c.Services[0].Limits = &spec.ServiceLimits{QuotaBytes: 100000}
	reject(t, c, "额度")
	c.Services[0].Limits = nil
	c.Nodes[0].Limits = &spec.NodeLimits{MaxIPs: 2}
	reject(t, c, "会话限制")
	c.Nodes[0].Limits = nil
	c.Templates[0].Driver = "iptables"
	if !get(t, must(t, c), "A", 10001).Meter {
		t.Fatal("iptables entry meter missing")
	}
	c.Templates[0].Meter = false
	reject(t, c, "计量")
	c.Services[0].WarnBytes = 0
	c.Templates[0].Driver = "nftables"
	c.Templates[0].TransitMeter = false
	c.Templates[0].Allow = []string{"::/0"}
	reject(t, c, "IPv4")
}

func TestInvalidCatalogIsAtomic(t *testing.T) {
	cases := []struct {
		why    string
		change func(*spec.Catalog)
	}{
		{"ID", func(c *spec.Catalog) { c.Nodes[0].ID = "a/b" }},
		{"名称", func(c *spec.Catalog) { c.Nodes[0].Name = "untrusted\nname" }},
		{"重复", func(c *spec.Catalog) { c.Nodes[1].ID = c.Nodes[0].ID }},
		{"重复", func(c *spec.Catalog) { c.Templates = append(c.Templates, c.Templates[0]) }},
		{"重复", func(c *spec.Catalog) { c.Services = append(c.Services, c.Services[0]) }},
		{"网卡", func(c *spec.Catalog) { c.Nodes[0].Interfaces = []string{"eth0", "eth0"} }},
		{"网卡", func(c *spec.Catalog) { c.Nodes[0].Interfaces = []string{"eth0\n"} }},
		{"出口 IP", func(c *spec.Catalog) { c.Nodes[0].EgressIP = "source.example.net" }},
		{"来源不明确", func(c *spec.Catalog) { c.Nodes[0].EgressIP = "" }},
		{"端口池", func(c *spec.Catalog) { c.Nodes[0].Pool = "10-1" }},
		{"端口", func(c *spec.Catalog) { c.Nodes[1].Excluded = []int{10001} }},
		{"排除", func(c *spec.Catalog) { c.Nodes[1].Excluded = []int{0} }},
		{"范围", func(c *spec.Catalog) { c.Nodes[2].UpMbps = 1_000_001 }},
		{"NAT", func(c *spec.Catalog) { c.Nodes[2].NAT = []spec.PortMap{{Port: 1, External: 2}, {Port: 3, External: 2}} }},
		{"不在端口池", func(c *spec.Catalog) { c.Nodes[0].Pool = "2222" }},
		{"协议", func(c *spec.Catalog) { c.Templates[0].Protocol = "http" }},
		{"来源", func(c *spec.Catalog) { c.Templates[0].Allow = nil }},
		{"驱动", func(c *spec.Catalog) { c.Templates[0].Driver = "unknown" }},
		{"入口", func(c *spec.Catalog) { c.Templates[0].Paths = nil }},
		{"重复", func(c *spec.Catalog) { c.Templates[0].Paths[1].Entry = "A" }},
		{"不存在", func(c *spec.Catalog) { c.Templates[0].Paths[1].Hops = []string{"absent"} }},
		{"循环", func(c *spec.Catalog) { c.Templates[0].Paths[1].Hops = []string{"x", "B"} }},
		{"8 层", func(c *spec.Catalog) {
			c.Templates[0].Driver = "gost"
			c.Templates[0].Paths[0].Hops = make([]string, 9)
		}},
		{"不存在", func(c *spec.Catalog) { c.Services[0].TemplateID = "absent" }},
		{"归属", func(c *spec.Catalog) { c.Services[0].Owner = "bad\nowner" }},
		{"端口", func(c *spec.Catalog) { c.Services[0].Port = 65536 }},
		{"落地", func(c *spec.Catalog) { c.Services[0].Target = "invalid" }},
		{"不存在", func(c *spec.Catalog) { c.Mappings = nil }},
		{"不存在", func(c *spec.Catalog) { c.Mappings[0].Sources = []string{"missing"} }},
		{"重复使用", func(c *spec.Catalog) { v := c.Mappings[0]; v.ID = "v2"; c.Mappings = append(c.Mappings, v) }},
		{"相同", func(c *spec.Catalog) { c.Mappings[0].Endpoint = c.Mappings[0].Target }},
		{"协议", func(c *spec.Catalog) { c.Mappings[0].Protocol = "bad" }},
		{"连接地址", func(c *spec.Catalog) { c.Mappings[0].Endpoint = "invalid" }},
		{"落地", func(c *spec.Catalog) { c.Mappings[0].Target = "invalid" }},
	}
	for i, tc := range cases {
		t.Run(fmt.Sprintf("%02d-%s", i, tc.why), func(t *testing.T) {
			c := vendor()
			tc.change(&c)
			reject(t, c, tc.why)
		})
	}
}

func TestLoopsIncludingNATAndCrossRoute(t *testing.T) {
	c := direct()
	for _, dest := range []string{"a.example.net:10001", "LOCALHOST:10001", "127.0.0.1:10001"} {
		c.Services[0].Target = dest
		reject(t, c, "循环")
	}
	c.Nodes[0].NAT = []spec.PortMap{{Port: 10001, External: 30000}}
	c.Services[0].Target = "A.EXAMPLE.NET:10002"
	c.Services = append(c.Services, spec.Service{ID: "two", TemplateID: "south", Port: 10002, Target: "a.example.net:30000"})
	reject(t, c, "循环")
	c.Templates[0].Protocol = "tcp"
	other := c.Templates[0]
	other.ID = "other"
	other.Protocol = "udp"
	c.Templates = append(c.Templates, other)
	c.Services[1].TemplateID = "other"
	_ = must(t, c)
	c = vendor()
	c.Mappings[0].Target = "192.0.2.12:10001"
	c.Services[0].Target = c.Mappings[0].Target
	reject(t, c, "循环")
	c = south()
	c.Services[0].Target = "10.21.0.8:23007"
	reject(t, c, "循环")
}

func BenchmarkThreeIngresses(b *testing.B) {
	c := south()
	for i := range c.Nodes {
		c.Nodes[i].Pool = "11000-24000"
		c.Nodes[i].Excluded = nil
	}
	c.Services = nil
	for i := range 1000 {
		c.Services = append(c.Services, spec.Service{ID: fmt.Sprintf("svc%d", i), TemplateID: "south", Target: fmt.Sprintf("target:%d", i+1)})
	}
	prior := must(b, c)
	b.ReportAllocs()
	for b.Loop() {
		must(b, c, prior)
	}
}

func TestNFTTransitMeterOnSharedHop(t *testing.T) {
	c := south()
	c.Templates[0].Driver = "nftables"
	c.Templates[0].TransitMeter = true
	c.Services[0].Target = "198.51.100.10:443"
	c.Nodes[0].Address = "192.0.2.10"
	for i := range c.Nodes {
		c.Nodes[i].Bind = c.Nodes[i].Address
	}
	p := must(t, c)
	x := get(t, p, "x", 23007)
	if len(p.Listeners) != 5 || !x.Meter || x.Role != "transit" || x.ServiceID != "" || get(t, p, "A", 10001).Meter {
		t.Fatal("shared transit metering attributed to entry", p)
	}
}
