package hostnet

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPermitBindsExactProjectionAndScope(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	pin, peer := identity.Hash(string(der)), strings.Repeat("1", 64)
	inst := spec.FirewallFeature + strings.Repeat("a", 32)
	now := time.Unix(2000000000, 0)
	rules := spec.FirewallRules([]spec.Listener{
		{ID: "b", Driver: "nftables-managed", Target: "not-on-host", AccessGroup: "office", Meter: true},
		{ID: "a", Driver: "iptables", Port: 30000, Protocol: "tcp", Allow: []string{"192.0.2.0/24"}, Target: "192.0.2.2:1234", Meter: true},
		{ID: "c", Driver: "native", Target: "private"},
	})
	if len(rules) != 2 || rules[0].ID != "a" || rules[1].Target != "" || rules[1].Meter || len(rules[1].Allow) != 1 || rules[1].Allow[0] != "0.0.0.0/0" {
		t.Fatal("projection", rules)
	}
	p, err := Issue(key, "node", inst, peer, 7, rules, nil, now)
	if err != nil || !Verify("node", inst, pin, p, rules, nil, now, false) {
		t.Fatal("permit", err)
	}
	if Verify("other", inst, pin, p, rules, nil, now, true) || Verify("node", inst+"x", pin, p, rules, nil, now, true) || Verify("node", inst, peer, p, rules, nil, now, true) {
		t.Fatal("wrong binding")
	}
	for _, change := range []func(*spec.HostPermit){
		func(q *spec.HostPermit) { q.Generation++ }, func(q *spec.HostPermit) { q.Until-- },
		func(q *spec.HostPermit) { q.Peer = pin }, func(q *spec.HostPermit) { q.Signature = nil },
	} {
		q := *p
		change(&q)
		if Verify("node", inst, pin, &q, rules, nil, now, true) {
			t.Fatal("changed permit")
		}
	}
	later := now.Add(time.Hour)
	if Verify("node", inst, pin, p, rules, nil, later, false) || !Verify("node", inst, pin, p, rules, nil, later, true) {
		t.Fatal("offline recovery")
	}
	rules[0].Port++
	if Verify("node", inst, pin, p, rules, nil, now, true) {
		t.Fatal("changed rules")
	}
	cmd := &spec.IngressCommand{ID: "policy", Lease: true}
	if _, err := Issue(key, "node", inst, peer, 8, rules, cmd, now); err == nil {
		t.Fatal("mixed permit")
	}
	p, err = Issue(key, "node", inst, peer, 8, nil, cmd, now)
	if err != nil || !Verify("node", inst, pin, p, nil, cmd, now, false) || Verify("node", inst, pin, p, nil, cmd, later, true) {
		t.Fatal("ingress freshness", err)
	}
	if Verify("node", inst, pin, p, nil, nil, now, true) || identity.VerifyProof(pin, p.Public, p.Signature, Challenge(inst, "nonce")) {
		t.Fatal("approval used in another context")
	}
}
