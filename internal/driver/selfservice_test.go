package driver

import (
	"context"
	"net/netip"
	"sync"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type selfAnswers struct {
	cname string
	ips   []netip.Addr
	n     int
}

func (r *selfAnswers) LookupCNAME(_ context.Context, _ string) (string, error) {
	return r.cname, nil
}
func (r *selfAnswers) LookupNetIP(_ context.Context, network, host string) ([]netip.Addr, error) {
	if network != "ip" || host != r.cname {
		return nil, spec.ErrSelfTarget
	}
	r.n++
	return r.ips, nil
}
func TestSelfServiceFinalResolution(t *testing.T) {
	p := &spec.SelfDialPolicy{Public: true, Ports: []spec.SelfPortRange{{First: 443, Last: 443}}, Domains: []string{"customer.example"}, Protected: []string{"45.244.171.2"}, Denied: []string{"45.244.171.5:443"}}
	answers := &selfAnswers{cname: "alias.customer.example.", ips: []netip.Addr{netip.MustParseAddr("45.244.171.3"), netip.MustParseAddr("2606:4700::123")}}
	v, e := resolveSelfDestination(t.Context(), answers, p, "entry.customer.example:443")
	if e != nil || v != "45.244.171.3:443" || answers.n != 1 {
		t.Fatal(v, e, answers.n)
	}
	for _, raw := range []string{"127.0.0.1", "::ffff:10.0.0.1", "169.254.169.254", "fd00::1", "45.244.171.2", "45.244.171.5"} {
		answers.ips[1] = netip.MustParseAddr(raw)
		if _, err := resolveSelfDestination(t.Context(), answers, p, "entry.customer.example:443"); err == nil {
			t.Fatalf("unsafe second answer accepted %s", raw)
		}
	}
	if answers.n != 7 {
		t.Fatal("stale DNS authorization reused")
	}
	answers.ips = answers.ips[:1]
	answers.cname = "outside.example."
	if _, err := resolveSelfDestination(t.Context(), answers, p, "entry.customer.example:443"); err == nil || answers.n != 7 {
		t.Fatal("unauthorized alias accepted")
	}
	answers.cname = "alias.customer.example."
	answers.ips = nil
	if _, err := resolveSelfDestination(t.Context(), answers, p, "entry.customer.example:443"); err == nil {
		t.Fatal("empty DNS response accepted")
	}
	if _, err := resolveSelfDestination(t.Context(), nil, nil, "10.0.0.1:443"); err != nil {
		t.Fatal("private operator transit changed")
	}
	manager := Manager{managementHost: "45.244.171.3"}
	cfg := &config{Listener: spec.Listener{Driver: "native", SelfTargets: p, Target: "45.244.171.3:443"}}
	if manager.prepareSelfDestination(cfg) == nil {
		t.Fatal("management origin accepted")
	}
	cfg.Target = "entry.customer.example:443"
	cfg.Driver = "realm"
	if manager.prepareSelfDestination(cfg) == nil {
		t.Fatal("unchecked external DNS accepted")
	}
}

func TestSelfObservedManagementPeer(t *testing.T) {
	m := &Manager{}
	p := &spec.SelfDialPolicy{Public: true, Ports: []spec.SelfPortRange{{First: 443, Last: 443}}, Domains: []string{"customer.test"}}
	resolver := &selfAnswers{cname: "final.customer.test.", ips: []netip.Addr{netip.MustParseAddr("45.244.171.5")}}
	if _, e := resolveSelfDestination(t.Context(), resolver, p, "final.customer.test:443", &m.selfPeers); e != nil {
		t.Fatal(e)
	}
	m.RememberManagementPeer("[::ffff:45.244.171.5]:9810")
	m.RememberManagementPeer("45.244.171.5:9810")
	if len(m.selfPeers.snapshot()) != 1 {
		t.Fatal("same peer duplicated")
	}
	for _, target := range []string{"45.244.171.5:443", "final.customer.test:443"} {
		if _, e := resolveSelfDestination(t.Context(), resolver, p, target, &m.selfPeers); e == nil {
			t.Fatal("active listener could access new management address", target)
		}
	}
	var wg sync.WaitGroup
	for i := 1; i <= 8; i++ {
		wg.Go(func() { m.RememberManagementPeer("controller.customer.test") })
	}
	wg.Wait()
	if len(m.selfPeers.snapshot()) != 2 {
		t.Fatal("concurrent peer updates duplicated")
	}
}
