package control

import (
	"crypto/tls"
	"crypto/x509"
	"net"
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestSelfExternalManagementWithoutAdvertise(t *testing.T) {
	db := subscriptionGuardDB(t)
	p := managementPolicy{Routes: []spec.ManagementRelayRoute{{Listen: "45.244.171.1:10010", Endpoint: "https://LINK.customer.test:10010", SSHAddress: "45.244.171.2:22"}}}
	settlementCheck(t, persist.Save(db, managementPolicyKey, p))
	leaf := &x509.Certificate{DNSNames: []string{"Management.Customer.Test", "*.service.customer.test"}, IPAddresses: []net.IP{net.ParseIP("45.244.171.3")}}
	s := &Server{tls: &tls.Config{Certificates: []tls.Certificate{{Leaf: leaf}}}}
	hosts, e := s.selfManagementHosts(db, spec.Catalog{}, nil)
	settlementCheck(t, e)
	for _, host := range []string{"45.244.171.1", "45.244.171.2", "45.244.171.3", "link.customer.test", "management.customer.test", "api.service.customer.test"} {
		if !spec.SelfHostProtected(hosts, host) {
			t.Fatal("missing protected endpoint", host)
		}
	}
	if spec.SelfHostProtected(hosts, "one.two.service.customer.test") {
		t.Fatal("wildcard matching outside one label")
	}
	s.options.Advertise = "https://[::ffff:45.244.171.4]:1234"
	hosts, e = s.selfManagementHosts(db, spec.Catalog{}, nil)
	settlementCheck(t, e)
	if !slices.Contains(hosts, "45.244.171.4") {
		t.Fatal("missing advertised mapped IPv4")
	}
}
