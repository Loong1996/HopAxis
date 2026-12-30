package node

import (
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/geodata"
	"github.com/Loong1996/HopAxis/v2/internal/ingress"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestIngressManagedBusinessOnly(t *testing.T) {
	n := meterNode(t, t.TempDir())
	n.o.ID = "edge"
	n.o.Controller = "https://192.0.2.1:30401"
	n.ingress.available = []string{"nft"}
	n.ingress.ports = map[string]bool{"tcp/30400": true, "tcp/30401": true}
	for _, driver := range []string{"gost", "realm", "nginx", "socat"} {
		original := spec.Listener{ID: "entry", ServiceID: "desk", NodeID: "edge", Driver: driver, Role: "entry", Protocol: "both", Port: 30400, Bind: "::", AccessGroup: "operators", AccessRevision: "1"}
		ls := []spec.Listener{original}
		choices := ingress.Options("edge", ls)
		if len(choices) != 2 || choices[0].Driver != driver {
			t.Fatal(choices)
		}
		p := spec.IngressPolicy{Backend: "nft", Digest: geodata.BuiltinDigest, Rules: choices[:1]}
		p.Rules[0].Mode = "deny"
		if n.ingressAuthorized(p, ls) != nil || ls[0].AccessGroup != "operators" {
			t.Fatal("authorized entry rejected", driver)
		}
		ls[0].AccessRevision = "2"
		if n.ingressAuthorized(p, ls) != nil {
			t.Fatal("access revision replaced plugin policy")
		}
		p.Rules[0].Protocol = "udp"
		if n.ingressAuthorized(p, ls) == nil {
			t.Fatal("unapproved UDP")
		}
		p.Rules[0].Protocol = "tcp"
		for _, change := range []func(*spec.Listener){
			func(l *spec.Listener) { l.Driver = "native" }, func(l *spec.Listener) { l.Driver = "external" },
			func(l *spec.Listener) { l.ServiceID = "other" }, func(l *spec.Listener) { l.Role = "transit" },
			func(l *spec.Listener) { l.NodeID = "other" }, func(l *spec.Listener) { l.Strategy = "reverse-exit" },
			func(l *spec.Listener) { l.ExternalProfile = "custom" }, func(l *spec.Listener) { l.RelayHop = true },
			func(l *spec.Listener) { l.DrainService = "other" }, func(l *spec.Listener) { l.WireGuard = "ops" },
		} {
			ls[0] = original
			change(&ls[0])
			if n.ingressAuthorized(p, ls) == nil {
				t.Fatal("foreign or changed entry accepted", driver)
			}
		}
		ls[0] = original
		ls[0].Port = 30401
		p.Rules[0].Port = 30401
		if n.ingressAuthorized(p, ls) == nil {
			t.Fatal("management port accepted")
		}
	}
}
