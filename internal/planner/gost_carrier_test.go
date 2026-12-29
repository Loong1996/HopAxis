package planner

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestGOSTCarrierPlan(t *testing.T) {
	for _, catalog := range []func() spec.Catalog{fixedRelayCatalog, exitsCatalog, standbyCatalog, privateCatalog} {
		c := catalog()
		legacy := must(t, c)
		c.Templates[0].Carrier = "tls"
		if !reflect.DeepEqual(legacy, must(t, c)) {
			t.Fatal("explicit TLS changed existing listener identities or requirements")
		}
		previous := legacy
		for _, carrier := range []string{"wss", "mux-tls", "mux-wss"} {
			c.Templates[0].Carrier = carrier
			p := must(t, c, previous)
			if len(p.Listeners) != len(legacy.Listeners) || !slices.ContainsFunc(p.Changes, func(s string) bool {
				return strings.Contains(s, "GOST 承载类型调整")
			}) {
				t.Fatal("carrier change missing from preview", p.Changes)
			}
			check := func(tunnels []spec.Tunnel) {
				t.Helper()
				for _, peer := range tunnels {
					if peer.Carrier != carrier {
						t.Fatalf("lost %s carrier for %s", carrier, peer.RelayID)
					}
				}
			}
			for i, listener := range p.Listeners {
				check([]spec.Tunnel{*listener.Tunnel})
				check(listener.Alternatives)
				check(listener.RelayChain)
				for _, branch := range listener.RelayPaths {
					check(branch.RelayChain)
					check(branch.Exits)
				}
				prior := previous.Listeners[i]
				if (listener.Role == "entry") != (listener.ID == prior.ID) {
					t.Fatal("carrier must keep entry ID and rotate each transit", listener.ID)
				}
				if !slices.Equal(listener.Allow, prior.Allow) || !slices.Equal(listener.Tunnel.Targets, prior.Tunnel.Targets) {
					t.Fatal("unexpected grant change", listener.NodeID)
				}
			}
			if q := must(t, c, p); len(q.Changes) != 0 || len(q.Order) != 0 {
				t.Fatal("unmodified plan reloaded", q.Changes)
			}
			previous = p
		}
	}
}

func TestGOSTCarrierPortSeparation(t *testing.T) {
	c := exitsCatalog()
	c.Templates[0].Paths = []spec.Path{{Entry: "A", Hops: []string{"x"}}}
	c.Templates[0].Policy = nil
	c.Nodes[3].Pool = "23007-23011"
	p := must(t, c)
	original := get(t, p, "x", 23007)
	for i, carrier := range []string{"tls", "wss", "mux-tls", "mux-wss", "wss"} {
		tpl := c.Templates[0]
		tpl.ID, tpl.Carrier = "carrier-"+string(rune('a'+i)), carrier
		c.Templates = append(c.Templates, tpl)
		s := c.Services[0]
		s.TemplateID, s.ID, s.Port = tpl.ID, tpl.ID, 10002+i
		s.Target = tpl.ID + ".test:443"
		c.Services = append(c.Services, s)
	}
	c.Nodes[0].Pool = "10000-10020"
	c.Nodes[3].Pool = "23007-23010"
	next := must(t, c, p)
	if len(next.Listeners) != len(c.Services)+4 {
		t.Fatal("expected four transit ports")
	}
	seen := map[string]bool{}
	for _, l := range next.Listeners {
		if l.Role == "entry" {
			continue
		}
		k := l.Tunnel.Carrier
		if seen[k] || k == "" && (l.ID != original.ID || l.Port != original.Port) {
			t.Fatal("incompatible port reuse", k)
		}
		seen[k] = true
		expected := map[string][]string{
			"":        {"carrier-a.test:443", "hk.example.org:443"},
			"wss":     {"carrier-b.test:443", "carrier-e.test:443"},
			"mux-tls": {"carrier-c.test:443"},
			"mux-wss": {"carrier-d.test:443"},
		}
		if !slices.Equal(l.Tunnel.Targets, expected[k]) {
			t.Fatal("cross-carrier grants", k, l.Tunnel.Targets)
		}
	}
	c.Nodes[3].Pool = "23007-23009"
	reject(t, c, "无可用")
}

func TestGOSTCarrierValidation(t *testing.T) {
	c := exitsCatalog()
	for _, carrier := range []string{"ws", "tcp", "QUIC", " WSS", "mux", "tls "} {
		c.Templates[0].Carrier = carrier
		reject(t, c, "承载类型")
	}
	for _, carrier := range []string{"tls", "wss", "mux-tls", "mux-wss"} {
		c = exitsCatalog()
		c.Templates[0].Carrier = carrier
		c.Templates[0].Policy = &spec.ExitPolicy{Strategy: "reverse", Exits: []string{"x"}}
		reject(t, c, "正向 GOST")
		c.Templates[0].Policy = nil
		c.Templates[0].Paths[0].Hops = []string{"x"}
		reject(t, c, "未经过自管 GOST")
		c.Templates[0].Driver = "native"
		reject(t, c, "正向 GOST")
	}
}
