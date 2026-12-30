package spec

import (
	"net/netip"
	"testing"
)

func TestSelfServiceTargetBoundaries(t *testing.T) {
	p := SelfDialPolicy{Public: true, Ports: []SelfPortRange{{443, 443}, {8443, 8445}}, Domains: []string{"customer.example"}, Protected: []string{"45.244.171.2", "admin.customer.example"}, Denied: []string{"45.244.171.3:8444"}}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"127.0.0.1", "127.1", "::ffff:127.0.0.1", "10.0.0.1", "::1", "0.0.0.0", "169.254.169.254", "168.63.129.16", "100.100.100.200", "100.64.0.1", "192.168.7.1", "192.0.2.1", "198.18.0.1", "203.0.113.1", "255.255.255.255", "238.1.2.3", "::", "fd00::1", "ff02::1", "fe80::2%eth0", "2001:db8::1", "2002:7f00:1::", "64:ff9b::7f00:1", "45.244.171.2", "::ffff:45.244.171.2", "admin.customer.example", "notcustomer.example", "a.customer.example.", "a.customer.example:443", "a..customer.example", "*.customer.example", "user@a.customer.example", "https://a.customer.example", "2130706433", "0012.030.1.2", "0x7f000001", "localhost", "x.customer.example\n"} {
		if v, e := p.Destination(h, 443); e == nil {
			t.Errorf("accepted %q as %q", h, v)
		}
	}
	for _, port := range []int{-1, 0, 80, 8444, 65535, 65536} {
		if _, e := p.Destination("45.244.171.3", port); e == nil {
			t.Errorf("accepted port %d", port)
		}
	}
	for host, want := range map[string]string{"45.244.171.3": "45.244.171.3:443", "::ffff:45.244.171.3": "45.244.171.3:443", "2606:4700::123": "[2606:4700::123]:443", "A.CUSTOMER.EXAMPLE": "a.customer.example:443"} {
		v, e := p.Destination(host, 443)
		if e != nil || v != want {
			t.Errorf("normalize %q got %q %v", host, v, e)
		}
	}
	p.Public = false
	if p.Validate() == nil || p.CheckAddress("45.244.171.3:443") == nil {
		t.Fatal("empty allowlist treated as public")
	}
	p.Ranges = []netip.Prefix{netip.MustParsePrefix("45.244.171.0/25")}
	p.Narrow = []netip.Prefix{netip.MustParsePrefix("45.244.171.0/30")}
	p.NarrowPorts = []SelfPortRange{{8443, 8443}}
	if p.Validate() != nil || p.CheckAddress("45.244.171.3:8443") != nil || p.CheckAddress("45.244.171.5:8443") == nil || p.CheckAddress("45.244.171.3:443") == nil {
		t.Fatal("grant and template did not intersect")
	}
	for _, cidr := range []string{"0.0.0.0/0", "::/0", "::ffff:8.0.0.0/104", "45.244.171.3/24", "192.0.0.0/8", "2000::/3", "198.16.0.0/12"} {
		if ValidSelfPrefix(netip.MustParsePrefix(cidr)) {
			t.Errorf("accepted unsafe prefix %s", cidr)
		}
	}
}
