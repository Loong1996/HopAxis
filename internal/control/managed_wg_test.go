package control

import (
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"net/netip"
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestManagedWGAuthorization(t *testing.T) {
	s, c := fixture(t)
	certs := map[string]*x509.Certificate{"a": join(t, s, "a"), "ix": join(t, s, "ix")}
	features := []string{"gost-relay", spec.ManagedWGFeature, "wireguard-v1"}
	pulse := func(id string, x *spec.ManagedWGReceipt) *spec.ManagedWGCommand {
		t.Helper()
		reply, e := s.exchange(certs[id], spec.Report{Status: spec.NodeStatus{ID: id, Drivers: features}, ManagedWG: x})
		if e != nil {
			t.Fatal(e)
		}
		if !slices.Contains(reply.Features, spec.ManagedWGFeature) {
			t.Fatal("no negotiated feature")
		}
		if x != nil && (reply.ManagedWGAck == nil || *reply.ManagedWGAck != *x) {
			t.Fatal("receipt not confirmed")
		}
		return reply.ManagedWG
	}
	addr := netip.MustParseAddr
	one := func() wgEdit {
		return wgEdit{Confirm: true, Action: "save", Catalog: 1, Definition: wgDefinition{Name: "eu", MTU: 1380, Members: []wgMember{
			{Node: "a", Local: addr("fd92::2")}, {Node: "ix", Local: addr("fd92::3"), Outer: addr("10.1.0.2"), Listen: 25601, External: 25601},
		}, Edges: []wgEdge{{From: "a", To: "ix", Ports: []uint16{20002}}}}}
	}
	write := func(ed wgEdit) error {
		return s.db.Update(func(tx *sql.Tx) error { _, e := wgChange(tx, ed); return e })
	}
	if write(one()) == nil {
		t.Fatal("unapproved nodes")
	}
	pulse("a", nil)
	pulse("ix", nil)
	for _, mutate := range []func(*wgEdit){
		func(c *wgEdit) { c.Confirm = false }, func(c *wgEdit) { c.Definition.Members[0].Local = addr("fd92::3") },
		func(c *wgEdit) { c.Definition.Members[0].Local = addr("127.0.0.1") },
		func(c *wgEdit) { c.Definition.Members[1].Outer = addr("10.1.0.3") },
		func(c *wgEdit) { c.Definition.Edges[0].To = "a" }, func(c *wgEdit) { c.Definition.Edges[0].Ports = []uint16{0} },
		func(c *wgEdit) { c.Definition.MTU = 1500 },
	} {
		bad := one()
		mutate(&bad)
		if write(bad) == nil {
			t.Fatal("invalid configuration accepted")
		}
	}
	if err := write(one()); err != nil {
		t.Fatal(err)
	}
	if write(one()) == nil {
		t.Fatal("stale update")
	}
	p := one()
	p.Revision = 1
	p.Definition.Name = "backup"
	if write(p) == nil {
		t.Fatal("double reservation")
	}
	for _, id := range []string{"a", "ix"} {
		cmd := pulse(id, nil)
		if cmd == nil || cmd.Action != "prepare" || cmd.Public != "" || len(cmd.Peers) != 0 {
			t.Fatal("not prepared")
		}
	}
	a, ix := spec.ManagedWGReceipt{Name: "eu", State: "prepared", Version: 1, Public: base64.StdEncoding.EncodeToString(append([]byte{1}, make([]byte, 31)...))}, spec.ManagedWGReceipt{Name: "eu", State: "prepared", Version: 1, Public: base64.StdEncoding.EncodeToString(append([]byte{2}, make([]byte, 31)...))}
	if pulse("a", &a) != nil {
		t.Fatal("early apply")
	}
	rc := pulse("ix", &ix)
	ec := pulse("a", nil)
	if rc == nil || ec == nil || rc.Action != "apply" || ec.Action != "apply" || len(rc.Peers[0].Accept) != 1 || ec.Peers[0].Endpoint.String() != "10.1.0.2:25601" || rc.Peers[0].Public != a.Public {
		t.Fatal("wrong grants")
	}
	c.Templates = []spec.Template{{ID: "t", Driver: "gost", WireGuard: "eu", Protocol: "both", Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}}}
	c.Services = []spec.Service{{ID: "s", TemplateID: "t", Target: "127.0.0.1:8080", Port: 19998}}
	if _, e := s.preview("admin", 1, c, nil); e == nil {
		t.Fatal("unconfirmed network")
	}
	a.State, ix.State = "active", "active"
	pulse("a", &a)
	pulse("ix", &ix)
	proposal, e := s.preview("admin", 1, c, nil)
	if e != nil || !slices.Equal(proposal.Plan.Routes[0].Via, []string{"[fd92::3]:20002"}) {
		t.Fatal(e, "overlay address")
	}
	if _, e = s.registration("ix", true); e != nil {
		t.Fatal(e)
	}
	deny := pulse("a", nil)
	if deny == nil || deny.Action != "block" {
		t.Fatal("peer identity revocation was ignored")
	}
	if _, e = s.apply("admin", proposal.ID); e == nil {
		t.Fatal("previous preview after revocation")
	}
}
