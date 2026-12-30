package planner

import (
	"reflect"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// These are self-service admission checks. A permitted combination must
// still satisfy the complete topology, driver and node capability checks.
func TestSelfTemplateAdmissionMatrix(t *testing.T) {
	direct := []spec.Path{{Entry: "a"}}
	relay := []spec.Path{{Entry: "a", Hops: []string{"exit"}}}
	vendor := []spec.Path{{Entry: "a"}, {Entry: "b", Mapping: "merchant"}}
	for _, test := range []struct {
		name           string
		t              spec.Template
		ips, dns, pool bool
	}{
		{"native", spec.Template{Driver: "native", Paths: direct}, true, true, true},
		{"native chained", spec.Template{Driver: "native", Paths: relay}, true, true, false},
		{"managed GOST", spec.Template{Driver: "gost", Paths: relay}, true, true, true},
		{"GOST policy", spec.Template{Driver: "gost", Paths: direct, Policy: &spec.ExitPolicy{Strategy: "random", Exits: []string{"a1", "a2"}}}, true, true, true},
		{"GOST reverse", spec.Template{Driver: "gost", Paths: direct, Policy: &spec.ExitPolicy{Strategy: "reverse", Exits: []string{"exit"}}}, true, true, false},
		{"WireGuard private", spec.Template{Driver: "native", Paths: direct, WireGuard: "private"}, false, false, false},
		{"GOST via WireGuard", spec.Template{Driver: "gost", Paths: relay, WireGuard: "private"}, true, true, true},
		{"mixed entry mapping", spec.Template{Driver: "native", Paths: vendor}, false, false, false},
		{"external", spec.Template{Driver: "external", Paths: direct}, false, false, false},
		{"GOST executable", spec.Template{Driver: "gost", Paths: direct}, true, false, false},
		{"Realm", spec.Template{Driver: "realm", Paths: direct}, true, false, false},
		{"FXP V1", spec.Template{Driver: "fxp-v1", Paths: relay}, true, false, false},
		{"FXP V2", spec.Template{Driver: "fxp-v2udp", Paths: relay}, true, false, false},
		{"FXP V3", spec.Template{Driver: "fxp-v3", Paths: relay}, true, false, false},
		{"Stream", spec.Template{Driver: "nginx", Paths: relay}, true, false, false},
		{"socat", spec.Template{Driver: "socat", Paths: direct}, true, false, false},
		{"iptables", spec.Template{Driver: "iptables", Paths: direct}, true, false, false},
		{"nftables", spec.Template{Driver: "nftables", Paths: direct}, true, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, a := range []struct{ dns, pool, ok bool }{{false, false, test.ips}, {true, false, test.dns}, {false, true, test.pool}, {true, true, test.dns && test.pool}} {
				e := SelfTemplateSupport(test.t, a.dns, a.pool)
				if (e == nil) != a.ok {
					t.Fatalf("domains=%v pool=%v allowed=%v error=%v", a.dns, a.pool, a.ok, e)
				}
			}
		})
	}
}

func TestSelfProxyDoesNotChangeInboundTrust(t *testing.T) {
	protocol := spec.Transport{ProxyReceive: true, ProxyTrusted: []string{"192.0.2.4"}, ProxySend: "v1", TLSServerName: "origin.test"}
	base := spec.Template{Driver: "native", Protocol: "tcp", Paths: []spec.Path{{Entry: "a"}}, Transport: &protocol}
	for _, driver := range []string{"native", "gost", "realm", "iptables", "nftables", "external"} {
		for _, proto := range []string{"tcp", "udp", "both"} {
			for _, mode := range []string{"off", "v1", "v2"} {
				t.Run(driver+"-"+proto+"-"+mode, func(t *testing.T) {
					template := base
					template.Driver = driver
					template.Protocol = proto
					valid := proto == "tcp" && driver != "iptables" && driver != "nftables" && driver != "external"
					s := spec.Service{ID: "ss-one", Owner: "selfservice-alice", DestinationID: "dest", Self: &spec.SelfRule{Source: "manual", Mode: "fixed", Protocol: proto, Proxy: mode}}
					result, err := selfTemplate(template, s)
					if (err == nil) != valid {
						t.Fatalf("expected accepted=%v: %v", valid, err)
					}
					if !valid {
						return
					}
					expect := protocol
					expect.ProxySend = mode
					if mode == "off" {
						expect.ProxySend = ""
					}
					if !reflect.DeepEqual(*result.Transport, expect) || base.Transport.ProxySend != "v1" || result.Transport == base.Transport {
						t.Fatal("outgoing setting mutated incoming trust or a shared template")
					}
				})
			}
		}
	}
}

func TestSelfStreamAndFXPTransport(t *testing.T) {
	tpl := spec.Template{Driver: "nginx", Protocol: "tcp", StreamProfile: "branch",
		Paths: []spec.Path{{Entry: "edge", Hops: []string{"exit"}}}}
	for _, s := range []spec.Transport{{ProxySend: "v1"}, {ProxySend: "v2"}, {ProxySend: "invalid"},
		{ProxyReceive: true, ProxyTrusted: []string{"192.0.2.8"}}, {TLSServerName: "outer.test"}, {FastOpen: true}} {
		tpl.Transport = &s
		if (checkStream(tpl) == nil) != (s.ProxySend == "v1" || s.ProxySend == "v2") {
			t.Fatal("unexpected allowed Stream transport", s)
		}
		tpl.Protocol = "udp"
		if checkStream(tpl) == nil {
			t.Fatal("UDP must never transmit a PROXY header")
		}
		tpl.Protocol = "tcp"
	}
	tpl = spec.Template{Driver: "fxp-v3", Protocol: "both", FXPV3Transport: "ws"}
	for _, p := range []string{"udp", "tcp", "both"} {
		s := spec.Service{ID: "ss-test", Owner: "selfservice-owner", DestinationID: "alias",
			Self: &spec.SelfRule{Mode: "fixed", Source: "manual", Protocol: p}}
		narrowed, err := selfTemplate(tpl, s)
		if err != nil || narrowed.Protocol != p || tpl.FXPV3Transport != "ws" ||
			(p == "udp") != (narrowed.FXPV3Transport == "") {
			t.Fatalf("bad protocol narrowing %s %+v %v", p, narrowed, err)
		}
	}
}
