package control

import (
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func testCustomerGrant() selfGrant {
	return selfGrant{First: 21000, Last: 21002, Limit: 3, Templates: []selfOption{{"tpl", "区域入口"}}, Destinations: []selfOption{},
		DestinationMode: "custom", Manual: true, Auto: true, Protocols: []string{"tcp"}, Addresses: []string{"45.244.171.0/24"},
		AddressMode: "allow", TargetPorts: "443,8443", AllowProxy: true, AllowTest: true}
}

func productSite(t *testing.T) (*inventorySite, commercePlan) {
	return productSiteWithQuota(t, 0)
}
func productSiteWithQuota(t *testing.T, quota uint64) (*inventorySite, commercePlan) {
	t.Helper()
	f := newInventorySite(t)
	p := commercePlan{Name: "自助套餐", Self: &selfProduct{Grant: testCustomerGrant(), Reserve: 2}, Days: 2, Price: 50, Stock: 1, Public: true, Up: 20, Down: 10}
	if quota > 0 {
		cur, _ := selfCurrent(t, f)
		cur.Catalog.Templates[0].Meter = true
		submit(t, f.Server, cur.Catalog, cur.Revision)
		p.Limits.QuotaBytes = quota
	}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		result, e := commerceOffer(tx, p)
		if e == nil {
			p = result.(commercePlan)
		}
		return e
	}))
	f.plan = p.ID
	for _, id := range []string{"a", "ix"} {
		_, e := f.exchange(f.peers[id], spec.Report{Status: spec.NodeStatus{ID: id, Drivers: []string{"native", "limits-v1", spec.SelfTargetFeature, spec.SharedFeature, "transport-v1", spec.RestartFeature}}})
		settlementCheck(t, e)
	}
	return f, p
}
func productAck(t *testing.T, f *inventorySite) {
	t.Helper()
	for range 8 {
		d, e := active(f.db)
		settlementCheck(t, e)
		if d.Job.ID == "" {
			settlementCheck(t, f.commerceReconcile())
			return
		}
		id := d.Job.Nodes[d.Job.Completed]
		a, e := read[spec.Assignment](f.db, "SELECT body FROM assignments WHERE id=?", id)
		settlementCheck(t, e)
		_, e = f.exchange(f.peers[id], spec.Report{Status: spec.NodeStatus{ID: id, Drivers: []string{"native", "limits-v1", spec.SelfTargetFeature, spec.SharedFeature, "transport-v1", spec.RestartFeature}, Revision: a.Revision},
			Applied: a.Generation, Operation: a.Operation})
		settlementCheck(t, e)
	}
	t.Fatal("deployment did not complete")
}
func productPurchase(t *testing.T, f *inventorySite, user string, client webClient) (string, string) {
	t.Helper()
	var version, sid string
	readRef := func(tx *sql.Tx) error {
		var e error
		sid, _, version, e = readSubscription(tx, user, f.plan)
		return e
	}
	settlementCheck(t, f.db.Update(readRef))
	buy := inventoryPurchase(user, f.plan, version)
	order := inventoryPost(t, client, "/portal/action", buy, 200)
	var value commerceOrder
	settlementCheck(t, json.Unmarshal(order, &value))
	if value.State != "completed" && value.State != "pending" {
		t.Fatal("unexpected initial order", value.State)
	}
	productAck(t, f)
	again := inventoryPost(t, client, "/portal/action", buy, 200)
	var replay commerceOrder
	settlementCheck(t, json.Unmarshal(again, &replay))
	if value.ID != replay.ID || replay.State != "completed" {
		t.Fatal("purchase replay was not idempotent")
	}
	settlementCheck(t, f.db.Update(readRef))
	if !strings.HasPrefix(sid, "sg-") {
		t.Fatal("purchase created a fixed subscription")
	}
	return sid, version
}
func selfCurrent(t *testing.T, f *inventorySite) (snapshot, selfRecord) {
	t.Helper()
	cur, e := current(f.db)
	settlementCheck(t, e)
	rec, e := selfLoad(f.db, f.user)
	settlementCheck(t, e)
	return cur, rec
}
func productCreate(t *testing.T, f *inventorySite, sid string, port int) string {
	t.Helper()
	cur, rec := selfCurrent(t, f)
	cmd := selfCommand{Account: f.user, Action: "create", Version: rec.Version, Revision: cur.Revision, Source: rec.source(sid).handle(f.user),
		Template: selfHandle(f.user, "t", "tpl"), Name: "订单获权", DestinationMode: "custom", TargetHost: "45.244.171.3", TargetPort: 443, Protocol: "tcp", Port: port, Auto: port == 0, Key: identity.Random()}
	post := func() string {
		b := inventoryPost(t, f.alice, "/portal/selfservice", cmd, 200)
		var out struct{ ID string }
		settlementCheck(t, json.Unmarshal(b, &out))
		return out.ID
	}
	id := post()
	productAck(t, f)
	if id == "" || post() != id {
		t.Fatal("duplicate service on retry")
	}
	return id
}

func TestSelfProductPurchaseRenewAndStop(t *testing.T) {
	f, _ := productSite(t)
	cur, rec := selfCurrent(t, f)
	g := testCustomerGrant()
	g.First = 21002
	grant := selfCommand{Account: f.user, Action: "grant", Version: rec.Version, Revision: cur.Revision, Grant: &g}
	inventoryPost(t, f.admin, "/selfservice", grant, 200)
	sid, _ := productPurchase(t, f, f.user, f.alice)
	cur, rec = selfCurrent(t, f)
	if len(cur.Catalog.Services) != 0 || len(cur.Plan.Listeners) != 0 || len(cur.Plan.SelfHolds) != 1 || !rec.Grant.Enabled || len(rec.Sources) != 1 {
		t.Fatal("placeholder or incorrect grant")
	}
	source := rec.Sources[sid]
	if source.ReservedFirst != 21000 || source.ReservedLast != 21001 || !source.usable(cur.Catalog) {
		t.Fatal("invalid port segment")
	}
	f.expectPlan(t, 1, 0, 0)
	inventoryPost(t, f.bob, "/portal/action", inventoryPurchase(f.sponsor, f.plan, "0"), 409)
	for _, port := range []int{21000, 21001} {
		bad := cur.Catalog
		bad.Services = []spec.Service{{ID: "other", TemplateID: "tpl", Target: "45.244.171.8:443", Port: port}}
		if _, e := planner.Build(bad, cur.Plan); e == nil {
			t.Fatalf("reserved port %d stolen", port)
		}
	}
	id := productCreate(t, f, sid, 0)
	cur, _ = selfCurrent(t, f)
	only := cur.Catalog.Services[0]
	if only.ID != id || only.Port != 21000 || only.Limits == nil || only.Limits.ExpiresAt == "" || only.UpMbps != 20 || only.DownMbps != 10 {
		t.Fatal("incorrect limits or allocation")
	}
	productCreate(t, f, sid, 0)
	cur, rec = selfCurrent(t, f)
	if len(cur.Catalog.Services) != 2 || cur.Catalog.Services[1].Port != 21001 {
		t.Fatal("wrong second allocation")
	}
	for _, v := range cur.Catalog.Services {
		if v.UpMbps != 10 || v.DownMbps != 5 {
			t.Fatal("granted multiple whole rates")
		}
	}
	inventoryPost(t, f.alice, "/portal/selfservice", selfCommand{Account: f.user, Action: "create", Version: rec.Version, Revision: cur.Revision, Source: source.handle(f.user), Name: "x", Port: 21002, Template: selfHandle(f.user, "t", "tpl"), DestinationMode: "custom", TargetHost: "45.244.171.3", TargetPort: 443}, 403)
	portHold := cur.Plan.SelfHolds[sid]
	newSID, version := productPurchase(t, f, f.user, f.alice)
	cur, rec = selfCurrent(t, f)
	if newSID != sid || portHold.First != cur.Plan.SelfHolds[sid].First || rec.Sources[sid].Grant.ExpiresAt <= source.Grant.ExpiresAt {
		t.Fatal("renewal dropped permissions or reallocated ports")
	}
	stop := commerceCommand{Action: "stop", ID: f.plan, Account: f.user, SubscriptionVersion: version, Key: identity.Random()}
	inventoryPost(t, f.admin, "/commerce/action", stop, 200)
	productAck(t, f)
	cur, rec = selfCurrent(t, f)
	if len(cur.Plan.SelfHolds) != 0 || len(cur.Plan.Listeners) != 0 || !rec.Sources[sid].Suspended || !rec.Grant.Enabled {
		t.Fatal("stop affected unrelated grant or retained seats")
	}
	for _, v := range cur.Catalog.Services {
		if !v.Disabled || !slices.Contains(v.Self.Stops, "subscription") {
			t.Fatal("rule did not retain its stop reason")
		}
	}
}

func TestSelfProductLastSeat(t *testing.T) {
	f, _ := productSite(t)
	cmd := func(uid string) any { return inventoryPurchase(uid, f.plan, "0") }
	inventoryRace(t, "/portal/action", [2]webClient{f.alice, f.bob}, [2]any{cmd(f.user), cmd(f.sponsor)})
	cur, _ := selfCurrent(t, f)
	if len(cur.Plan.SelfHolds) != 1 || len(cur.Catalog.Services) != 0 {
		t.Fatal("oversold or running placeholder")
	}
	f.expectPlan(t, 1, 0, 0)
}
