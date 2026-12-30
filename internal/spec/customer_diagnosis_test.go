package spec

import (
	"net/netip"
	"testing"
)

func TestDiagnosisTargetRequiresExplicitApproval(t *testing.T) {
	const endpoint = "45.244.171.3:443"
	ip := netip.MustParsePrefix("45.244.171.3/32")
	subnet := netip.MustParsePrefix("45.244.171.0/24")
	p := SelfDialPolicy{Public: true, Ports: []SelfPortRange{{443, 443}}, Domains: []string{"edge.customer.test"}}
	check := func(target string, want bool) {
		t.Helper()
		if p.DiagnosisTarget(target) != want {
			t.Fatalf("target %q expected %v with %+v", target, want, p)
		}
	}
	check(endpoint, false)
	check("edge.customer.test:443", false)
	p.Public = false
	p.Ranges = []netip.Prefix{subnet}
	check(endpoint, false)
	check("edge.customer.test:443", false)
	p.Narrow = []netip.Prefix{ip}
	check(endpoint, true)
	check("45.244.171.4:443", false)
	check("edge.customer.test:443", true)
	check("other.edge.customer.test:443", false)
	p.Ports = []SelfPortRange{{1, 65535}}
	check(endpoint, false)
	p.NarrowPorts = []SelfPortRange{{443, 443}}
	check(endpoint, true)
	p.Protected = []string{"*.customer.test", "45.244.171.3"}
	check(endpoint, false)
	check("edge.customer.test:443", false)
}
