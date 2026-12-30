package control

import (
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func policyRule(id string) accountLimitRule {
	return accountLimitRule{Account: id, Enabled: true, MultiplierMilli: 1000, Direction: "total", Cycle: "monthly", ResetDay: 1}
}
func policyHeartbeat(t *testing.T, f *inventorySite) {
	t.Helper()
	for _, id := range []string{"a", "ix"} {
		a, _ := read[spec.Assignment](f.db, "SELECT body FROM assignments WHERE id=?", id)
		_, e := f.exchange(f.peers[id], spec.Report{Status: spec.NodeStatus{ID: id, Revision: a.Revision, Drivers: []string{"native", "limits-v1", spec.AccountLimitFeature, spec.AccountSessionFeature, spec.AccountPolicyFeature, spec.SelfTargetFeature, spec.SharedFeature, "transport-v1", spec.RestartFeature}}, Applied: a.Generation, Operation: a.Operation})
		settlementCheck(t, e)
	}
}
func policyDynamic(mode string) spec.ProductRate {
	return spec.ProductRate{RateMode: mode, TriggerMbps: 10, LimitMbps: 5, ReleaseMbps: 2, TriggerSeconds: 5, ReleaseSeconds: 10, CooldownSeconds: 30}
}
func TestAccountPolicyProductAndDisplay(t *testing.T) {
	f, p := selfMeteredFixture(t)
	cur, rec := selfCurrent(t, f)
	p.Direction = "total2"
	p.Grant.Up = 20
	p.Grant.Limits = &spec.ServiceLimits{ProductRate: policyDynamic("entry")}
	inventoryPost(t, f.admin, "/selfservice", selfCommand{Account: f.user, Action: "meter_offer", Revision: cur.Revision, Version: rec.Version, Metered: &selfMeterRequest{Product: &p}}, 200)
	p.Version++
	claim := selfClaimRequest(t, f, p, f.user)
	inventoryPost(t, f.alice, "/portal/selfservice", claim, 409)
	policyHeartbeat(t, f)
	inventoryPost(t, f.alice, "/portal/selfservice", claim, 200)
	inventoryPost(t, f.alice, "/portal/selfservice", claim, 200)
	_, rec = selfCurrent(t, f)
	var sid string
	for id := range rec.Sources {
		sid = id
	}
	id := productCreate(t, f, sid, 0)
	policyHeartbeat(t, f)
	productCreate(t, f, sid, 0)
	cur, rec = selfCurrent(t, f)
	var entry spec.Listener
	for _, l := range cur.Plan.Listeners {
		if l.Role != "entry" {
			continue
		}
		if l.UpMbps != 20 || l.Limits == nil || l.Limits.ProductRate != policyDynamic("entry") {
			t.Fatal("lost per-entry policy", l.UpMbps, l.Limits)
		}
		if l.ServiceID == id {
			entry = l
		}
	}
	now := time.Now().UTC()
	batch := spec.Batch{ID: identity.Random(), Usage: []spec.Usage{{Day: now.Format(time.DateOnly), Role: "entry", NodeID: "a", ServiceID: id, ListenerID: entry.ID, RX: 1 << 28, TX: 1 << 28}}}
	for range 2 {
		settlementCheck(t, f.db.Update(func(tx *sql.Tx) error { return saveBatch(tx, "a", batch) }))
		settlementCheck(t, f.selfMeterScan(now, true))
	}
	f.expect(t, commerceMaxCents-200-150, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	rule := policyRule(f.user)
	rule.DisplayCycle = "daily"
	rule.AllowReset = true
	rule.MaxRules = 2
	rule.MaxPorts = 2
	inventoryPost(t, f.admin, "/account-limits", rule, 200)
	readView := func() accountDisplay {
		raw, _ := f.alice.call(t, "GET /portal/account-limits/usage?account="+f.user, "", 200)
		var v accountDisplay
		settlementCheck(t, json.Unmarshal(raw, &v))
		return v
	}
	f.bob.call(t, "GET /portal/account-limits/usage?account="+f.user, "", 401)
	v := readView()
	if v.Metered.Total != 1<<29 || v.Plan.Total != 0 {
		t.Fatal("wrong display", v)
	}
	reset := map[string]any{"account": f.user, "version": v.Version}
	inventoryRace(t, "/account-limits/usage", [2]webClient{f.admin, f.admin}, [2]any{reset, reset})
	v = readView()
	if v.Metered.Total != 0 || v.Version != 1 {
		t.Fatal("baseline race", v)
	}
	cmd := selfCommand{Action: "reset", Key: identity.Random(), Account: f.user, Revision: cur.Revision, Version: rec.Version, Preview: true, Reset: &selfReset{Scope: "display", Rule: id, Reason: "重置展示"}}
	inventoryPost(t, f.bob, "/portal/selfservice", cmd, 401)
	var preview struct{ Ticket string }
	settlementCheck(t, json.Unmarshal(inventoryPost(t, f.alice, "/portal/selfservice", cmd, 200), &preview))
	cmd.Preview = false
	cmd.Reset.Ticket = preview.Ticket
	cmd.Reset.Scope = "grant"
	inventoryPost(t, f.alice, "/portal/selfservice", cmd, 403)
	cmd.Reset.Scope = "display"
	for range 2 {
		inventoryPost(t, f.alice, "/portal/selfservice", cmd, 200)
	}
	settlementCheck(t, f.selfMeterScan(now, true))
	f.expect(t, commerceMaxCents-350, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	orders, e := meteredOrders(f.db, sid)
	settlementCheck(t, e)
	if order := orders[batch.Usage[0].Day]; order.Paid != 150 || order.RX != 1<<28 || order.TX != 1<<28 {
		t.Fatal("display reset changed cost", order)
	}
	batch.ID = identity.Random()
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error { return saveBatch(tx, "a", batch) }))
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		v, e := accountDisplayRead(tx, f.user, now.AddDate(0, 0, 1), nil)
		if v.Metered.Total != 1<<29 {
			t.Errorf("automatic reset affected metered usage: %+v", v)
		}
		return e
	}))
}
func TestAccountPolicyFixedSharedAndAdmission(t *testing.T) {
	f := newInventorySite(t)
	cur, _ := selfCurrent(t, f)
	c := cur.Catalog
	c.Templates[0].Paths = []spec.Path{{Entry: "a"}, {Entry: "ix"}}
	c.Templates[0].Meter = true
	for i := range c.Nodes {
		c.Nodes[i].Pool = "21000-21002"
	}
	submit(t, f.Server, c, cur.Revision)
	p := commercePlan{Name: "多入口订阅", Price: 10, Days: 1, Template: "tpl", Destination: "dest", Public: true, Up: 20, Down: 12, Limits: spec.ServiceLimits{ProductRate: policyDynamic("shared"), QuotaBytes: 1024, MultiplierMilli: 2000, Direction: "total"}}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		out, e := commerceOffer(tx, p)
		if e == nil {
			f.plan = out.(commercePlan).ID
		}
		return e
	}))
	if e := f.buy(); e == nil {
		t.Fatal("old node assigned product")
	}
	policyHeartbeat(t, f)
	r := policyRule(f.user)
	r.Drivers = []string{"native"}
	r.Tunnels = []string{"direct"}
	r.MaxPorts = 1
	r.MaxRules = 1
	r.Expires = time.Now().Add(time.Hour).Unix()
	r.ActiveSeconds = 10
	r.MaxIPs = 2
	r.OverMbps = 2
	r.QuotaBytes = 100
	save := func() { t.Helper(); var e error; r, e = f.updateAccountLimit(r); settlementCheck(t, e) }
	save()
	if e := f.buy(); e == nil {
		t.Fatal("ignored port count")
	}
	r.MaxPorts = 2
	r.NoCreate = true
	save()
	if e := f.buy(); e == nil {
		t.Fatal("creation allowed")
	}
	r.NoCreate = false
	r.Drivers = []string{"gost"}
	save()
	if e := f.buy(); e == nil {
		t.Fatal("driver ignored")
	}
	r.Drivers = []string{"native"}
	r.Tunnels = []string{"reverse"}
	save()
	if e := f.buy(); e == nil {
		t.Fatal("tunnel ignored")
	}
	r.Tunnels = []string{"direct"}
	save()
	f.expect(t, commerceMaxCents-200, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	settlementCheck(t, f.buy())
	d, e := active(f.db)
	settlementCheck(t, e)
	if len(d.Job.Nodes) != 2 {
		t.Fatal("not multi-node")
	}
	for _, l := range d.Next.Plan.Listeners {
		if l.Role == "entry" && (l.UpMbps != 10 || l.DownMbps != 6 || l.Limits.RateShares != 2 || l.Limits.MultiplierMilli != 2000) {
			t.Fatal("incorrect assignment", l)
		}
	}
	for range 2 {
		policyHeartbeat(t, f)
	}
	settlementCheck(t, f.commerceReconcile())
	cur, _ = selfCurrent(t, f)
	if len(cur.Plan.Listeners) != 2 {
		t.Fatal("no confirmed entries")
	}
	now := time.Now().UTC()
	for _, l := range cur.Plan.Listeners {
		batch := spec.Batch{ID: identity.Random(), Usage: []spec.Usage{{Day: now.Format(time.DateOnly), Role: "entry", NodeID: l.NodeID, ServiceID: l.ServiceID, ListenerID: l.ID, RX: 30, TX: 40}}}
		settlementCheck(t, f.db.Update(func(tx *sql.Tx) error { return saveBatch(tx, l.NodeID, batch) }))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		runtime, e := f.accountRuntime(tx, now, deployment{}, nil, true)
		if e != nil {
			return e
		}
		pool := runtime.pools[f.user]
		if pool.used() != 140 {
			t.Errorf("raw account incorrectly doubled %d", pool.used())
		}
		for _, node := range []string{"a", "ix"} {
			limit := pool.instruction(node)
			if limit.Paused || limit.BytesPerSecond != 125000 || limit.Expires != r.Expires || limit.ActiveSeconds != 10 {
				t.Errorf("overage or deadline not applied %+v", limit)
			}
		}
		v, e := accountDisplayRead(tx, f.user, now, nil)
		if v.Plan.Total != 140 || v.Metered.Total != 0 {
			t.Errorf("plan display %+v", v)
		}
		return e
	}))
}
func TestAccountPolicyDoublePrecision(t *testing.T) {
	r := meteredRate{Unit: "GB", PriceMilli: 1, Multiplier: 1000}
	sample := meteredOrder{RX: 150000000000, TX: 100000000000, Reported: 1}
	got, rem, ok := r.nextCost(meteredOrder{}, sample, "total2", 0)
	if !ok || got != 0 || rem != r.denominator()/2 {
		t.Fatal(got, rem, ok)
	}
	got, rem, ok = r.nextCost(sample, sample, "total2", rem)
	if !ok || got != 0 || rem != r.denominator()/2 {
		t.Fatal("duplicate batch doubled carry")
	}
	got, rem, ok = r.nextCost(meteredOrder{}, sample, "total2", rem)
	if !ok || got != 1 || rem != 0 {
		t.Fatal("lost carry", got, rem, ok)
	}
}

func TestAccountPolicyMeteredInventoryFreeze(t *testing.T) {
	f := newMeteredStockSite(t)
	cmd := f.stock(t, 0, 0, 0, -1)
	policy := policyDynamic("entry")
	cmd.Action, cmd.Stock, cmd.RuleLimit, cmd.Product, cmd.Double = "inventory", new(1), new(1), &policy, new(true)
	inventoryPost(t, f.admin, "/metered", cmd, 200)
	policyHeartbeat(t, f)
	grant := grantStock(f.stock(t, 0, 0, 0, 1), f.user, "line-a")
	for range 2 {
		inventoryPost(t, f.admin, "/metered", grant, 200)
	}
	policyHeartbeat(t, f)
	settlementCheck(t, f.meteredReconcile())
	cur, _ := selfCurrent(t, f)
	if len(cur.Plan.Listeners) != 1 || cur.Plan.Listeners[0].Limits.ProductRate != policy {
		t.Fatal("missing template throttle")
	}
	cmd = f.stock(t, 1, 0, 1, 0)
	cmd.Action, cmd.Stock, cmd.RuleLimit, cmd.Product, cmd.Double = "inventory", new(1), new(1), &spec.ProductRate{}, new(false)
	inventoryPost(t, f.admin, "/metered", cmd, 200)
	list, e := meteredLoad(f.db)
	settlementCheck(t, e)
	if len(list) != 1 || list[0].Product == nil || *list[0].Product != policy || !list[0].Double {
		t.Fatal("template change rewrote grant")
	}
}

func TestAccountPolicySelfSharedContract(t *testing.T) {
	f, _ := productSiteWithQuota(t, 100)
	policyHeartbeat(t, f)
	plan := commercePlan{Name: "动态权益", Self: &selfProduct{Grant: testCustomerGrant()}, Days: 1, Price: 1, Public: true, Up: 20, Down: 12, Limits: spec.ServiceLimits{ProductRate: policyDynamic("shared"), QuotaBytes: 1024, MultiplierMilli: 2000, Direction: "total"}}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		out, e := commerceOffer(tx, plan)
		if e == nil {
			f.plan = out.(commercePlan).ID
		}
		return e
	}))
	sid, _ := productPurchase(t, f, f.user, f.alice)
	productCreate(t, f, sid, 0)
	policyHeartbeat(t, f)
	productCreate(t, f, sid, 0)
	cur, rec := selfCurrent(t, f)
	if len(cur.Catalog.Services) != 2 {
		t.Fatal("unconfirmed")
	}
	for _, v := range cur.Catalog.Services {
		if v.UpMbps != 10 || v.DownMbps != 6 || v.Limits.RateShares != 2 || v.GrantQuota == nil || v.GrantQuota.Raw() != 512 {
			t.Fatal("wrong entitlement", v)
		}
	}
	if rec.Sources[sid].Grant.Limits.RateShares != 0 {
		t.Fatal("allocation leaked into contract")
	}
	policyHeartbeat(t, f)
	r := policyRule(f.user)
	r.MaxRules = 2
	r.DisplayCycle = "daily"
	inventoryPost(t, f.admin, "/account-limits", r, 200)
	create := selfCommand{Account: f.user, Action: "create", Version: rec.Version, Revision: cur.Revision, Source: rec.source(sid).handle(f.user), Template: selfHandle(f.user, "t", "tpl"), Name: "超额", DestinationMode: "custom", TargetHost: "45.244.171.3", TargetPort: 443, Protocol: "tcp", Auto: true, Key: identity.Random()}
	inventoryPost(t, f.alice, "/portal/selfservice", create, 409)
	today := time.Now().UTC()
	l := cur.Plan.Listeners[0]
	for _, entry := range cur.Plan.Listeners {
		if entry.Role == "entry" {
			l = entry
			break
		}
	}
	b := spec.Batch{ID: identity.Random(), Usage: []spec.Usage{{Role: "entry", Day: today.Format(time.DateOnly), NodeID: l.NodeID, ServiceID: l.ServiceID, ListenerID: l.ID, RX: 9, TX: 10}}}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		if e := saveBatch(tx, l.NodeID, b); e != nil {
			return e
		}
		v, e := accountDisplayRead(tx, f.user, today, nil)
		if e != nil {
			return e
		}
		if v.Plan.Total != 19 {
			t.Errorf("plan bytes %+v", v)
		}
		v, e = accountDisplayRead(tx, f.user, today.AddDate(0, 0, 1), nil)
		if v.Plan.Total != 0 {
			t.Errorf("scheduled display reset failed %+v", v)
		}
		return e
	}))
}

func TestAccountPolicyReservedPortLimit(t *testing.T) {
	f, p := selfMeteredFixture(t)
	r := policyRule(f.user)
	r.MaxPorts = 1
	var e error
	r, e = f.updateAccountLimit(r)
	settlementCheck(t, e)
	claim := selfClaimRequest(t, f, p, f.user)
	inventoryPost(t, f.alice, "/portal/selfservice", claim, 409)
	cur, rec := selfCurrent(t, f)
	if len(cur.Plan.SelfHolds) != 0 || len(rec.Sources) != 0 {
		t.Fatal("rejected claim held ports")
	}
	r.MaxPorts = 2
	_, e = f.updateAccountLimit(r)
	settlementCheck(t, e)
	inventoryPost(t, f.alice, "/portal/selfservice", claim, 200)
	_, rec = selfCurrent(t, f)
	for sid := range rec.Sources {
		productCreate(t, f, sid, 0)
		productCreate(t, f, sid, 0)
	}
}
