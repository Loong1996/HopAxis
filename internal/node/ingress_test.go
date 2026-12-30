package node

import (
	"fmt"
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/geodata"
	"github.com/Loong1996/HopAxis/v2/internal/ingress"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestIngressAdmissionAndLegacyPeer(t *testing.T) {
	n := meterNode(t, t.TempDir())
	n.o.ID = "node"
	n.o.Controller = "https://192.0.2.1:30401"
	n.proxy = "http://192.0.2.1:30402"
	n.managementRelay.client.Paths = []spec.ManagementEndpoint{{ID: "private", Endpoint: "https://[2001:db8::1]:30403"}}
	n.managementRelay.client.Direct = "https://192.0.2.1:30404"
	n.managementRelay.routes = []spec.ManagementRelayRoute{{Listen: "127.0.0.1:30405", Endpoint: "https://192.0.2.1:30406", SSHAddress: "[2001:db8::3]:30407"}}
	n.ingress.available = []string{"nft"}
	n.ingress.ports = map[string]bool{}
	for port := 30400; port <= 30407; port++ {
		n.ingress.ports[fmt.Sprintf("tcp/%d", port)] = true
		listeners := []spec.Listener{{ID: "entry", ServiceID: "sample", NodeID: "node", Bind: "::", Port: port, Driver: "native", Role: "entry", Protocol: "tcp"}}
		p := spec.IngressPolicy{Backend: "nft", Digest: geodata.BuiltinDigest, Rules: ingress.Options("node", listeners)}
		p.Rules[0].Mode = "deny"
		if valid := n.ingressAuthorized(p, listeners) == nil; valid != (port == 30400) {
			t.Fatalf("management collision %d accepted=%v", port, valid)
		}
	}
	n.ingress.receipt = spec.IngressReceipt{ID: "one-command"}
	r := spec.Report{}
	n.ingressReport(&r)
	if r.Ingress != nil || !slices.Contains(r.Status.Drivers, spec.IngressFeature) {
		t.Fatal("sent an extension before negotiation")
	}
	n.features = []string{spec.IngressFeature}
	r = spec.Report{}
	n.ingressReport(&r)
	if r.Ingress == nil || r.Ingress.ID != "one-command" {
		t.Fatal("negotiated receipt missing")
	}
	n.features = nil
	r = spec.Report{}
	n.ingressReport(&r)
	if r.Ingress != nil {
		t.Fatal("legacy fallback leaked a receipt")
	}
}

func TestIngressRejectsForeignCleanupMarker(t *testing.T) {
	n := meterNode(t, t.TempDir())
	marker := []ingress.Handle{{Backend: "iptables", Name: "INPUT", V4: true, Ports: []int{30400}}}
	if e := persist.Save(n.db, ingressOwnersKey, marker); e != nil {
		t.Fatal(e)
	}
	if reclaimIngress(n.db) == nil {
		t.Fatal("malformed chain accepted")
	}
}
