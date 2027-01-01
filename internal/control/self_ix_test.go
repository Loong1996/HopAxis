package control

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPureIXPurchaseBinding(t *testing.T) {
	f := newInventorySite(t)
	cur, _ := selfCurrent(t, f)
	c := cur.Catalog
	c.Templates = append(c.Templates, spec.Template{ID: "ixonly", Name: "Internal", Meter: true, Driver: "native", Protocol: "tcp", Allow: []string{"192.0.2.0/24"}, Paths: []spec.Path{{Entry: "ix"}}})
	submit(t, f.Server, c, cur.Revision)
	for _, id := range []string{"a", "ix"} {
		_, e := f.exchange(f.peers[id], spec.Report{Status: spec.NodeStatus{ID: id, Drivers: []string{"native", "limits-v1", spec.SelfTargetFeature, spec.SharedFeature, "transport-v1", spec.RestartFeature}}})
		settlementCheck(t, e)
	}
	g := testCustomerGrant()
	g.AllowProxy = false
	g.IX = &ixOptions{MaxIPs: 2, ChangeSeconds: 3600}
	g.First, g.Last = 20001, 20003
	g.Templates = []selfOption{{"ixonly", "Test IX"}}
	p := commercePlan{Name: "IX Only", Self: &selfProduct{Grant: g, Reserve: 2}, Days: 30, Price: 10, Stock: 1, Public: true, Limits: spec.ServiceLimits{QuotaBytes: 1073741824}}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		v, e := commerceOffer(tx, p)
		if e == nil {
			f.plan = v.(commercePlan).ID
		}
		return e
	}))
	sid, _ := productPurchase(t, f, f.user, f.alice)
	cur, rec := selfCurrent(t, f)
	cmd := selfCommand{Account: f.user, Action: "create", Version: rec.Version, Revision: cur.Revision, Source: rec.source(sid).handle(f.user), Template: selfHandle(f.user, "t", "ixonly"), Name: "example", DestinationMode: "custom", TargetHost: "45.244.171.3", TargetPort: 443, Protocol: "tcp", Auto: true, Key: identity.Random()}
	inventoryPost(t, f.alice, "/portal/selfservice", cmd, 409)
	bind := selfCommand{Account: f.user, Action: "ix_fronts", Version: rec.Version, Revision: cur.Revision, Source: cmd.Source, Key: identity.Random()}
	for _, fronts := range [][]string{{"192.0.2.0/24"}, {"192.0.2.1", "192.0.2.1"}, {"192.0.2.1", "192.0.2.2", "192.0.2.3"}, {"127.0.0.1"}, {"1.1.1.1"}} {
		bind.Fronts = fronts
		inventoryPost(t, f.alice, "/portal/selfservice", bind, 422)
	}
	bind.Fronts = []string{"192.0.2.31"}
	inventoryPost(t, f.alice, "/portal/selfservice", bind, 200)
	inventoryPost(t, f.alice, "/portal/selfservice", bind, 200)
	_, rec = selfCurrent(t, f)
	cmd.Version = rec.Version
	inventoryPost(t, f.alice, "/portal/selfservice", cmd, 200)
	productAck(t, f)
	cur, _ = selfCurrent(t, f)
	if len(cur.Plan.Listeners) != 1 {
		t.Fatal("extra listeners")
	}
	l := cur.Plan.Listeners[0]
	if l.NodeID != "ix" || l.Role != "entry" || len(l.Shared) != 1 || l.Target != "45.244.171.3:443" || l.Allow[0] != "192.0.2.31/32" {
		t.Fatal("misconfigured", l)
	}
	raw, _ := f.alice.call(t, "GET /portal/selfservice?account="+f.user, "", 200)
	var got struct {
		Rules []struct {
			Endpoints  []string
			TargetHost string `json:"target_host"`
		}
	}
	settlementCheck(t, json.Unmarshal(raw, &got))
	if len(got.Rules) != 1 || len(got.Rules[0].Endpoints) != 1 || got.Rules[0].Endpoints[0] != "10.1.0.2:20001" || strings.Contains(string(raw), "10.1.0.1") {
		t.Fatal("unexpected endpoints", got)
	}
	t.Log("customer endpoints", got.Rules[0].Endpoints, "listeners", len(cur.Plan.Listeners), "self-supplied target", got.Rules[0].TargetHost)

	cur, rec = selfCurrent(t, f)
	bind.Source = "unknown"
	bind.Version, bind.Revision, bind.Key = rec.Version, cur.Revision, identity.Random()
	bind.Fronts = []string{"192.0.2.32"}
	inventoryPost(t, f.alice, "/portal/selfservice", bind, 403)
	bind.Source = cmd.Source
	inventoryPost(t, f.alice, "/portal/selfservice", bind, 429)
	src := rec.Sources[sid]
	src.FrontAt -= 3601
	rec.Sources[sid] = src
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error { return persist.Save(tx, "selfservice/"+f.user, rec) }))
	inventoryPost(t, f.alice, "/portal/selfservice", bind, 200)
	rejectSelfAssignment(t, f)
	cur, rec = selfCurrent(t, f)
	if rec.Sources[sid].Fronts[0] != "192.0.2.31" || rec.Sources[sid].FrontAt != src.FrontAt || cur.Plan.Listeners[0].Allow[0] != "192.0.2.31/32" {
		t.Fatal("binding or cooldown not rolled back")
	}
	bind.Version, bind.Revision, bind.Key = rec.Version, cur.Revision, identity.Random()
	inventoryPost(t, f.alice, "/portal/selfservice", bind, 200)
	_, before := selfCurrent(t, f)
	if before.Sources[sid].Fronts[0] != "192.0.2.31" {
		t.Fatal("binding published before deployment")
	}
	productAck(t, f)
	cur, rec = selfCurrent(t, f)
	if rec.Sources[sid].Fronts[0] != "192.0.2.32" || cur.Plan.Listeners[0].Allow[0] != "192.0.2.32/32" || l.ID != cur.Plan.Listeners[0].ID {
		t.Fatal("rebind did not preserve meter and replace ACL")
	}
}

func TestVendorFixedSubscription(t *testing.T) {
	f := newInventorySite(t)
	cur, _ := selfCurrent(t, f)
	c := cur.Catalog
	c.Mappings = []spec.Mapping{{ID: "raw", Pool: "supplier", Confirmed: true, Endpoint: "ix.example.org:443", Target: c.Destinations[0].Target, Protocol: "tcp", Sources: []string{"a"}}}
	c.Templates = append(c.Templates, spec.Template{ID: "mixed", Name: "mixed", Driver: "native", Protocol: "tcp", Allow: []string{"192.0.2.10"}, Paths: []spec.Path{{Entry: "a"}}, Meter: true, Policy: &spec.ExitPolicy{Strategy: "failover", Exits: []string{"@supplier", "ix"}}})
	submit(t, f.Server, c, cur.Revision)
	for _, id := range []string{"a", "ix"} {
		_, e := f.exchange(f.peers[id], spec.Report{Status: spec.NodeStatus{ID: id, Drivers: []string{"native", "limits-v1", "dispatch-v1", "exit-policy-v1", spec.NativeExitFeature, spec.VendorExitFeature}}})
		settlementCheck(t, e)
	}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		p, err := commerceOffer(tx, commercePlan{Name: "hybrid", Template: "mixed", Destination: "dest", Public: true, Days: 30, Price: 5, Limits: spec.ServiceLimits{QuotaBytes: 1 << 30}})
		if err == nil {
			f.plan = p.(commercePlan).ID
		}
		return err
	}))
	settlementCheck(t, f.buy())
	productAck(t, f)
	cur, _ = selfCurrent(t, f)
	if len(cur.Plan.Routes) != 1 || len(cur.Plan.Listeners) != 2 || cur.Plan.Routes[0].Exits[0].Mapping != "raw" {
		t.Fatal(cur.Plan)
	}
	c = cur.Catalog
	c.Mappings[0].Endpoint = "wrong.test:443"
	if _, err := f.preview("admin", cur.Revision, c, nil); err == nil {
		t.Fatal("redirected reserved port")
	}
	c.Mappings[0].Endpoint = "ix.example.org:443"
	extra := c.Mappings[0]
	extra.ID, extra.Endpoint = "raw2", "ix.example.org:444"
	c.Mappings = append(c.Mappings, extra)
	submit(t, f.Server, c, cur.Revision)
	cur, _ = selfCurrent(t, f)
	if cur.Plan.Routes[0].Exits[0].Mapping != "raw" {
		t.Fatal("adding stock moved active subscription")
	}
}
