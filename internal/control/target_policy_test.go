package control

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	targetPreview = "POST /target-policy/preview"
	targetApply   = "POST /target-policy/apply"
)

func targetCheck(t *testing.T, w webClient, cmd string) targetReview {
	t.Helper()
	path := "GET /target-policy"
	if cmd != "" {
		path = targetPreview
	}
	raw, _ := w.call(t, path, cmd, 200)
	var out targetReview
	if err := json.Unmarshal(raw, &out); err != nil || cmd != "" && out.Ticket == "" {
		t.Fatal(string(raw), err)
	}
	return out
}

func targetConfirm(t *testing.T, w webClient, p targetReview) {
	t.Helper()
	body := fmt.Sprintf(`{"ticket":%q}`, p.Ticket)
	w.call(t, targetApply, body, 200)
	w.call(t, targetApply, body, 409)
}

func TestTargetPolicyExactMatching(t *testing.T) {
	for _, raw := range []string{"*.test:80", "host", "http://a:80", "10.0.0.0/8:80", "bad:0", "bad:65536", "[fe80::1%en0]:443", "2001:db8::10:443"} {
		if _, err := canonicalTargets([]string{raw}); err == nil {
			t.Fatal("invalid target", raw)
		}
	}
	db := subscriptionGuardDB(t)
	targets, err := canonicalTargets([]string{"  private.EXAMPLE.:00443 ", "[2001:0db8::10]:443", "192.0.2.20:80", "vendor.example:443"})
	if err != nil || !slices.Contains(targets, "private.example:443") || !slices.Contains(targets, "[2001:db8::10]:443") {
		t.Fatal(targets, err)
	}
	settlementCheck(t, persist.Save(db, targetPolicyKey, targetPolicy{Version: 1, Targets: targets}))
	c := guardCatalog()
	idx := indexTargets(c, targets)
	if hits := idx.hits(c.Services[0]); len(hits) != 2 || hits[0].Kind != "primary" || hits[1].Kind != "mapping" {
		t.Fatal(hits)
	}
	for _, addr := range []string{"private.example:444", "a.private.example:443", "192.0.2.20:81"} {
		if len(idx.hits(spec.Service{Target: addr})) > 0 {
			t.Fatal("matched unrelated endpoint", addr)
		}
	}
	for _, s := range []spec.Service{
		{ID: "a", Target: "PRIVATE.EXAMPLE:443"}, {ID: "a", Target: "192.0.2.20:080", Disabled: true},
		{ID: "a", Target: "good.test:443", Targets: &spec.TargetPool{Addresses: []string{"good.test:443", "[2001:db8:0::10]:00443"}}},
		{ID: "a", Target: "good.test:443", DestinationID: "fixed"}, {ID: "a", TemplateID: "tpl", Target: "good.test:443"},
	} {
		next := c
		next.Services = []spec.Service{s}
		if err := guardTargetPolicy(db, spec.Catalog{}, next); err == nil {
			t.Fatal("admitted", s)
		}
	}
	next := guardCatalog()
	next.Nodes[2].Address = "192.0.2.24"
	settlementCheck(t, guardTargetPolicy(db, c, next))
	next.Templates[0].Allow = []string{"0.0.0.0/0"}
	if err := guardTargetPolicy(db, c, next); err == nil {
		t.Fatal("template bypass")
	}
}

func TestTargetPolicyAuthorityAndStalePlan(t *testing.T) {
	s, c := fixture(t)
	guest := testConsole(t, s)
	guest.call(t, "GET /target-policy", "", 401)
	admin := guest.login(t)
	raw, _ := admin.call(t, "POST /keys", `{"scope":"write","name":"write-test"}`, 200)
	var key struct{ Token string }
	settlementCheck(t, json.Unmarshal(raw, &key))
	writer := guest
	writer.token = key.Token
	writer.call(t, "GET /target-policy", "", 403)
	writer.call(t, targetPreview, "{}", 403)
	writer.call(t, targetApply, "{}", 403)
	for _, bad := range []string{`{}`, `{"revision":1,"version":0,"action":"set"}`, `{"revision":1,"version":0,"action":"set","targets":["A.test:443","a.test.:0443"]}`, `{"revision":1,"version":0,"action":"stop","services":[]}`} {
		admin.call(t, targetPreview, bad, 422)
	}
	c.Templates = []spec.Template{{ID: "t", Driver: "native", Protocol: "tcp", Allow: []string{"192.0.2.1"}, Paths: []spec.Path{{Entry: "ix"}}}}
	c.Services = []spec.Service{{ID: "batch", Target: "EXAMPLE.test.:0443", TemplateID: "t", Disabled: true}}
	stale, err := s.preview("admin", 1, c, nil)
	settlementCheck(t, err)
	cmd := `{"revision":1,"version":0,"action":"set","targets":["example.test:443"]}`
	p := targetCheck(t, admin, cmd)
	if got := targetCheck(t, admin, ""); got.Version != 0 || len(got.Targets) != 0 {
		t.Fatal("preview modified policy")
	}
	guest.login(t).call(t, targetApply, fmt.Sprintf(`{"ticket":%q}`, p.Ticket), 409)
	admin.call(t, targetApply, fmt.Sprintf(`{"ticket":%q,"action":"stop"}`, p.Ticket), 400)
	targetConfirm(t, admin, p)
	admin.call(t, targetPreview, cmd, 409)
	if _, err = s.apply("admin", stale.ID); err == nil || !strings.Contains(err.Error(), "禁止转发") {
		t.Fatal("stale plan admitted", err)
	}
	for _, actor := range []string{"admin", "key:write", "selfservice:portal:alice", "member-rollout:group"} {
		if _, err = s.preview(actor, 1, c, nil); err == nil || !strings.Contains(err.Error(), "禁止转发") {
			t.Fatal(actor, err)
		}
	}
}

func TestTargetPolicyStopRestoreAndRollback(t *testing.T) {
	s, c := fixture(t)
	admin := testConsole(t, s).login(t)
	peer := join(t, s, "ix")
	status := spec.NodeStatus{ID: "ix", Drivers: []string{"native", "targets-v1"}}
	_, err := s.exchange(peer, spec.Report{Status: status})
	settlementCheck(t, err)
	ack := func() {
		t.Helper()
		a, err := read[spec.Assignment](s.db, "SELECT body FROM assignments WHERE id=?", "ix")
		settlementCheck(t, err)
		_, err = s.exchange(peer, spec.Report{Applied: a.Generation, Operation: a.Operation, Status: status})
		settlementCheck(t, err)
	}
	c.Templates = []spec.Template{{ID: "t", Driver: "native", Protocol: "tcp", Allow: []string{"192.0.2.1"}, Paths: []spec.Path{{Entry: "ix"}}}}
	c.Services = []spec.Service{
		{ID: "live", TemplateID: "t", Target: "primary.test:443", Targets: &spec.TargetPool{Strategy: "failover", Addresses: []string{"primary.test:443", "Alt.TEST.:443"}}},
		{ID: "off", TemplateID: "t", Target: "alt.test:443", Disabled: true},
		{ID: "sold", TemplateID: "t", Target: "alt.test:443", Owner: "portal-test"},
		{ID: "ordinary", TemplateID: "t", Target: "alt.test:444"},
	}
	submit(t, s, c, 1)
	ack()
	set := `{"revision":2,"version":0,"action":"set","targets":["alt.test:443"]}`
	p := targetCheck(t, admin, set)
	if len(p.Services) != 3 || p.Services[0].Hits[0].Kind != "alternate" || p.Services[0].Action != "stop" || p.Services[1].Action != "" || p.Services[2].Protected == "" {
		t.Fatal(p)
	}
	targetConfirm(t, admin, p)
	stop := `{"revision":2,"version":1,"action":"stop","services":["live"]}`
	admin.call(t, targetPreview, strings.Replace(stop, `"live"`, `"live","sold"`, 1), 409)
	admin.call(t, targetPreview, strings.Replace(stop, `"live"`, `"off"`, 1), 409)
	targetConfirm(t, admin, targetCheck(t, admin, stop))
	admin.call(t, targetPreview, stop, 409)
	d, err := active(s.db)
	settlementCheck(t, err)
	settlementCheck(t, s.cancel("admin", d.Job.ID))
	ack()
	if row := targetCheck(t, admin, "").Services[0]; row.Stopped || row.Disabled {
		t.Fatal("compensation marked as stopped", row)
	}
	targetConfirm(t, admin, targetCheck(t, admin, stop))
	ack()
	report := targetCheck(t, admin, "")
	if report.Revision != 4 || !report.Services[0].Stopped || report.Services[1].Stopped || report.Services[2].Disabled {
		t.Fatal(report)
	}
	admin.call(t, "POST /history/2/preview", "{}", 409)
	restore := `{"revision":4,"version":1,"action":"restore","services":["live"]}`
	admin.call(t, targetPreview, restore, 409)
	targetConfirm(t, admin, targetCheck(t, admin, `{"revision":4,"version":1,"action":"set","targets":[]}`))
	report = targetCheck(t, admin, "")
	if len(report.Services) != 1 || report.Services[0].Action != "restore" || !report.Services[0].Disabled {
		t.Fatal(report)
	}
	restore = strings.Replace(restore, `"version":1`, `"version":2`, 1)
	admin.call(t, targetPreview, strings.Replace(restore, `"live"`, `"off"`, 1), 409)
	targetConfirm(t, admin, targetCheck(t, admin, restore))
	ack()
	cur, err := current(s.db)
	settlementCheck(t, err)
	if cur.Catalog.Services[0].Disabled || !cur.Catalog.Services[1].Disabled || len(targetCheck(t, admin, "").Services) != 0 {
		t.Fatal(cur.Catalog.Services)
	}
	events, _ := admin.call(t, "GET /audit", "", 200)
	for _, action := range []string{"target_policy_set", "target_policy_stop", "target_policy_restore"} {
		if !strings.Contains(string(events), action) {
			t.Fatal(action)
		}
	}
}

func TestTargetPolicyManagedPaths(t *testing.T) {
	f := newSettlementSite(t)
	guest := testConsole(t, f.Server)
	admin := guest.login(t)
	targetConfirm(t, admin, targetCheck(t, admin, `{"revision":2,"version":0,"action":"set","targets":["DEST.test.:443"]}`))
	if err := f.buy(); err == nil || !strings.Contains(err.Error(), "禁止转发") || strings.Contains(err.Error(), "dest.test") {
		t.Fatal("commerce bypass or leak", err)
	}
	f.expect(t, 0, "SELECT count(*) FROM commerce_orders")
	f.expect(t, commerceMaxCents-200, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	id, user := paymentBuyer(t, f.Server, guest, "second@example.test")
	grant := selfCommand{Action: "grant", Account: id, Revision: 2, Grant: &selfGrant{Limit: 1, First: 21000, Last: 21002, Templates: []selfOption{{"tpl", "entry"}}, Destinations: []selfOption{{"dest", "exit"}}}}
	body, _ := json.Marshal(grant)
	admin.call(t, "POST /selfservice", string(body), 200)
	cmd := selfCommand{Action: "create", Name: "rule", Account: id, Version: 1, Revision: 2, Port: 21001, Template: selfHandle(id, "t", "tpl"), Destination: selfHandle(id, "d", "dest")}
	body, _ = json.Marshal(cmd)
	user.call(t, "POST /portal/selfservice", string(body), 409)
	cur, err := current(f.db)
	settlementCheck(t, err)
	svc := spec.Service{ID: "grant", Target: "dest.test:443", TemplateID: "tpl", Disabled: true}
	cur.Catalog.Services = []spec.Service{svc}
	svc.Disabled = false
	g := &meteredGrant{ID: identity.Random()}
	err = f.db.Update(func(tx *sql.Tx) error { return g.deploy(tx, cur, svc, true) })
	if err == nil || !strings.Contains(err.Error(), "禁止转发") {
		t.Fatal("metered bypass", err)
	}
	f.expect(t, 2, "SELECT count(*) FROM jobs")
	// A subscription sold before the list changed can still be stopped in
	// the original business workflow. A renewal must not extend it.
	targetConfirm(t, admin, targetCheck(t, admin, `{"revision":2,"version":1,"action":"set","targets":[]}`))
	settlementCheck(t, f.buy())
	f.ack(t, "ix")
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	p := targetCheck(t, admin, `{"revision":3,"version":2,"action":"set","targets":["dest.test:443"]}`)
	if len(p.Services) != 1 || p.Services[0].Action != "" || !strings.Contains(p.Services[0].Protected, "订阅") {
		t.Fatal(p.Services)
	}
	targetConfirm(t, admin, p)
	if err := f.buy(); err == nil || !strings.Contains(err.Error(), "禁止转发") {
		t.Fatal("subscription renewal admitted", err)
	}
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders")
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		_, _, version, err := readSubscription(tx, f.user, f.plan)
		if err != nil {
			return err
		}
		_, err = commercePurchaseTx(tx, f.user, commercePurchase{Plan: f.plan, Key: identity.Random(), Version: version}, "stop")
		return err
	}))
	d, err := active(f.db)
	settlementCheck(t, err)
	for _, id := range d.Job.Nodes {
		f.ack(t, id)
	}
	settlementCheck(t, f.commerceReconcile())
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders WHERE kind='stop' AND state='completed'")
}

func TestTargetPolicyInvalidatesChangedAndRecycledServices(t *testing.T) {
	db := subscriptionGuardDB(t)
	c := guardCatalog()
	v := c.Services[1]
	v.ID, v.Owner, v.Disabled = "line", "", true
	c.Services = []spec.Service{v}
	commit := func(c spec.Catalog, job string) {
		t.Helper()
		settlementCheck(t, db.Update(func(tx *sql.Tx) error {
			return commitTargetPolicy(tx, c, spec.Job{ID: job})
		}))
	}
	for _, edit := range []func(*spec.Catalog){
		func(c *spec.Catalog) { c.Services = nil },
		func(c *spec.Catalog) { c.Services[0].Target = "elsewhere.test:443" },
		func(c *spec.Catalog) { c.Templates[0].Allow = []string{"0.0.0.0/0"} },
	} {
		settlementCheck(t, persist.Save(db, targetStopsKey, targetStops{Stopped: map[string]string{}, Pending: "job", Services: []string{v.ID}}))
		commit(c, "job")
		stops, err := loadTargetStops(db)
		if err != nil || stops.Stopped[v.ID] == "" {
			t.Fatal("stop not recorded", err)
		}
		next := guardCatalog()
		next.Services = []spec.Service{v}
		edit(&next)
		commit(next, "edit")
		commit(c, "reuse")
		stops, err = loadTargetStops(db)
		if err != nil || len(stops.Stopped) != 0 {
			t.Fatal("reused service inherited previous stop", err)
		}
	}
}
