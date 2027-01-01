package control

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestMeasurementProofIdentityLifetimeAndFamily(t *testing.T) {
	s, c := fixture(t)
	join(t, s, "a")
	join(t, s, "ix")
	from, to := c.Nodes[0], c.Nodes[1]
	host := "ix.example.test"
	key := planner.IXSourceKey(from, to, host)
	route := &ixState{edge: planner.IXLink{Key: key, From: from.ID, To: to.ID, Host: host, Protocol: "tcp"}}
	paths := pathProofs{key: route}
	if e := s.db.Update(func(tx *sql.Tx) error {
		a, e := streamPeerID(tx, from.ID)
		if e != nil {
			return e
		}
		b, e := streamPeerID(tx, to.ID)
		if e != nil {
			return e
		}
		v := ixProof{at: time.Now(), from: a, to: b, id: "receipt", port: 20002, external: 20002, addresses: []string{"192.0.2.7", "192.0.2.8", "192.0.2.7"}, peers: []string{from.Address, from.Address, from.Address}}
		route.lanes[0].proof = v
		st := spec.NodeStatus{Drivers: []string{spec.AutoPortFeature, spec.PathProbeFeature}, Resources: &spec.Resources{ProbePort: 19001, Addresses: []string{"2001:db8::7", "192.0.2.1"}}}
		if addrs := traceAddresses(paths, tx, from, to, host, st, "0.0.0.0"); addrs != "192.0.2.7,192.0.2.8" {
			t.Fatal(addrs)
		}
		if addrs := traceAddresses(paths, tx, from, to, host, st, "::"); addrs != "2001:db8::7" {
			t.Fatal(addrs)
		}
		if _, ok := paths.verified(tx, from, to, host, 1); ok {
			t.Fatal("TCP proof used for UDP")
		}
		if _, ok := paths.verified(tx, from, to, "other.test", 0); ok {
			t.Fatal("crossed host boundary")
		}
		for _, edit := range []func(*ixProof){
			func(p *ixProof) { p.at = p.at.Add(-9 * time.Minute) }, func(p *ixProof) { p.at = p.at.Add(time.Minute) },
			func(p *ixProof) { p.from = b }, func(p *ixProof) { p.to = a }, func(p *ixProof) { p.id = "" }, func(p *ixProof) { p.peers = p.peers[:1] },
		} {
			x := v
			edit(&x)
			route.lanes[0].proof = x
			if _, ok := paths.verified(tx, from, to, host, 0); ok {
				t.Fatal("accepted stale or malformed evidence")
			}
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	// A sender may only report actual dial addresses of the chosen family.
	receipt := &spec.IXReport{Destinations: []string{"192.0.2.1", "192.0.2.1", "192.0.2.1"}, Proofs: []string{strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)}}
	if !validIXResult(receipt, route.edge, false) || validIXResult(receipt, route.edge, true) {
		t.Fatal("invalid proof direction")
	}
	route.edge.Host = "192.0.2.9"
	if validIXResult(receipt, route.edge, false) {
		t.Fatal("replaced fixed host")
	}
}
