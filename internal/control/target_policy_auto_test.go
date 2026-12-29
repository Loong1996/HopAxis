package control

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func targetEdit(t *testing.T, admin webClient, managed bool, targets ...string) targetReview {
	t.Helper()
	state := targetCheck(t, admin, "")
	enabled := true
	cmd := targetCommand{Revision: &state.Revision, Version: &state.Version, Action: "set", Automatic: &enabled, Managed: managed, Targets: append([]string{}, targets...)}
	body, err := json.Marshal(cmd)
	settlementCheck(t, err)
	return targetCheck(t, admin, string(body))
}

func targetRetry(t *testing.T, admin webClient) targetReview {
	t.Helper()
	state := targetCheck(t, admin, "")
	return targetCheck(t, admin, fmt.Sprintf(`{"revision":%d,"version":%d,"action":"retry"}`, state.Revision, state.Version))
}

func targetFinish(t *testing.T, f *settlementSite) {
	t.Helper()
	d, err := active(f.db)
	settlementCheck(t, err)
	if d.Job.ID == "" {
		t.Fatal("missing deployment")
	}
	for _, id := range d.Job.Nodes[d.Job.Completed:] {
		f.ack(t, id)
	}
}

func targetCheckStep(t *testing.T, p targetReview, id, planned, reason string) {
	t.Helper()
	for _, r := range p.Services {
		if r.ID == id && r.Planned == planned && strings.Contains(r.Skip, reason) {
			return
		}
	}
	t.Fatalf("missing %s / %s / %s in %+v", id, planned, reason, p.Services)
}

func TestTargetPolicyAutoOfflineRetryAndKeep(t *testing.T) {
	f := newSettlementSite(t)
	admin := testConsole(t, f.Server).login(t)
	cur, err := current(f.db)
	settlementCheck(t, err)
	c := cur.Catalog
	c.Templates = []spec.Template{
		{ID: "local", Driver: "native", Protocol: "tcp", Allow: []string{"192.0.2.1"}, Paths: []spec.Path{{Entry: "a"}}},
		{ID: "remote", Driver: "native", Protocol: "tcp", Allow: []string{"192.0.2.1"}, Paths: []spec.Path{{Entry: "ix"}}},
	}
	c.Services = []spec.Service{
		{ID: "early", TemplateID: "local", Target: "dest.test:443", Port: 21001},
		{ID: "late", TemplateID: "remote", Target: "dest.test:443"},
		{ID: "manual", TemplateID: "local", Target: "dest.test:443", Disabled: true},
		{ID: "legacy", TemplateID: "local", Target: "old.test:443", Port: 21002},
	}
	submit(t, f.Server, c, cur.Revision)
	targetFinish(t, f)
	targetConfirm(t, admin, targetCheck(t, admin, `{"revision":3,"version":0,"action":"set","targets":["old.test:443"]}`))
	targetConfirm(t, admin, targetCheck(t, admin, `{"revision":3,"version":1,"action":"stop","services":["legacy"]}`))
	targetFinish(t, f)
	admin.call(t, targetPreview, `{"revision":4,"version":1,"action":"set","targets":[],"managed":true}`, 422)
	preview := targetEdit(t, admin, false, "dest.test:443")
	targetCheckStep(t, preview, "early", "stop", "")
	targetCheckStep(t, preview, "late", "stop", "")
	targetCheckStep(t, preview, "manual", "", "")
	targetCheckStep(t, preview, "legacy", "", "")
	_, err = f.db.Exec("UPDATE nodes SET status=?, token='', expires=0 WHERE id=?", []byte(`{"id":"ix"}`), "ix")
	settlementCheck(t, err)
	admin.call(t, targetApply, fmt.Sprintf(`{"ticket":%q}`, preview.Ticket), 409)
	if p := targetCheck(t, admin, ""); p.Version != 1 || p.Automatic {
		t.Fatal(p)
	}
	p := targetEdit(t, admin, false, "dest.test:443")
	targetCheckStep(t, p, "late", "", "离线")
	targetCheckStep(t, p, "early", "stop", "")
	targetConfirm(t, admin, p)
	if last := targetCheck(t, admin, "").Last; last.State != "pending" || last.Node != "a" || last.Job == "" {
		t.Fatal(last)
	}
	targetFinish(t, f)
	if last := targetCheck(t, admin, "").Last; last.State != "partial" || last.Skipped["late"] == "" {
		t.Fatal(last)
	}
	admin.call(t, targetPreview, `{"revision":5,"version":2,"action":"set","targets":[]}`, 422)
	f.ack(t, "ix")
	retry := targetRetry(t, admin)
	targetCheckStep(t, retry, "late", "stop", "")
	targetCheckStep(t, retry, "early", "", "")
	targetConfirm(t, admin, retry)
	d, err := active(f.db)
	settlementCheck(t, err)
	settlementCheck(t, f.cancel("admin", d.Job.ID))
	if p := targetCheck(t, admin, ""); p.Last.State != "rolling_back" {
		t.Fatal(p)
	}
	targetFinish(t, f)
	if p := targetCheck(t, admin, ""); p.Last.State != "failed" || p.Services[1].Stopped || p.Last.Error == "" {
		t.Fatal(p)
	}
	targetConfirm(t, admin, targetRetry(t, admin))
	targetFinish(t, f)
	p = targetCheck(t, admin, "")
	targetConfirm(t, admin, targetCheck(t, admin, fmt.Sprintf(`{"revision":%d,"version":2,"action":"keep","services":["early"]}`, p.Revision)))
	clear := targetEdit(t, admin, false)
	targetCheckStep(t, clear, "late", "restore", "")
	targetCheckStep(t, clear, "early", "", "")
	targetConfirm(t, admin, clear)
	targetFinish(t, f)
	cur, err = current(f.db)
	settlementCheck(t, err)
	for _, v := range cur.Catalog.Services {
		if v.Disabled == (v.ID == "late") {
			t.Fatalf("wrong service restored: %+v", v)
		}
	}
}

func TestTargetPolicyAutoSubscriptionAndRevokedAccount(t *testing.T) {
	f := newSettlementSite(t)
	admin := testConsole(t, f.Server).login(t)
	settlementCheck(t, f.buy())
	targetFinish(t, f)
	settlementCheck(t, f.commerceReconcile())
	p := targetEdit(t, admin, false, "dest.test:443")
	id := p.Services[0].ID
	targetCheckStep(t, p, id, "", "未授权")
	p = targetEdit(t, admin, true, "dest.test:443")
	targetCheckStep(t, p, id, "stop", "")
	targetConfirm(t, admin, p)
	targetFinish(t, f)
	if err := f.buy(); err == nil {
		t.Fatal("renewed policy hold")
	}
	p = targetEdit(t, admin, true)
	targetCheckStep(t, p, id, "restore", "")
	targetConfirm(t, admin, p)
	f.ack(t, "ix")
	_, err := f.db.Exec("UPDATE commerce_accounts SET enabled=? WHERE id=?", false, f.user)
	settlementCheck(t, err)
	f.ack(t, "a")
	if last := targetCheck(t, admin, "").Last; last.State != "rolling_back" || !strings.Contains(last.Error, "账户") {
		t.Fatal(last)
	}
	targetFinish(t, f)
	p = targetRetry(t, admin)
	targetCheckStep(t, p, id, "", "账户已停用")
	_, err = f.db.Exec("UPDATE commerce_accounts SET enabled=? WHERE id=?", true, f.user)
	settlementCheck(t, err)
	admin.call(t, targetApply, fmt.Sprintf(`{"ticket":%q}`, p.Ticket), 409)
	p = targetRetry(t, admin)
	targetCheckStep(t, p, id, "restore", "")
	targetConfirm(t, admin, p)
	targetFinish(t, f)
	if got := targetCheck(t, admin, ""); got.Last.State != "succeeded" || len(got.Services) != 0 {
		t.Fatal(got)
	}
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders")

	// A business stop can settle while the policy has already disabled the
	// catalog row. It changes the entitlement without changing Disabled.
	targetConfirm(t, admin, targetEdit(t, admin, true, "dest.test:443"))
	targetFinish(t, f)
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		_, _, version, err := readSubscription(tx, f.user, f.plan)
		if err != nil {
			return err
		}
		_, err = commercePurchaseTx(tx, f.user, commercePurchase{Plan: f.plan, Version: version, Key: identity.Random()}, "stop")
		return err
	}))
	settlementCheck(t, f.commerceReconcile())
	targetCheckStep(t, targetEdit(t, admin, true), id, "", "订阅已停用")
}

func TestTargetPolicyAutoMixedDeltaAndPortConflict(t *testing.T) {
	f := newSettlementSite(t)
	admin := testConsole(t, f.Server).login(t)
	cur, err := current(f.db)
	settlementCheck(t, err)
	c := cur.Catalog
	c.Templates[0].Paths = []spec.Path{{Entry: "a"}}
	c.Services = []spec.Service{
		{ID: "lower", TemplateID: "tpl", Target: "lower.test:443", Port: 21000},
		{ID: "one", TemplateID: "tpl", Target: "one.test:443"},
		{ID: "two", TemplateID: "tpl", Target: "two.test:443", Port: 21002},
	}
	submit(t, f.Server, c, cur.Revision)
	targetFinish(t, f)
	targetConfirm(t, admin, targetEdit(t, admin, false, "one.test:443"))
	targetFinish(t, f)
	cur, err = current(f.db)
	settlementCheck(t, err)
	cur.Catalog.Services[0].Disabled = true
	submit(t, f.Server, cur.Catalog, cur.Revision)
	targetFinish(t, f)
	p := targetEdit(t, admin, false, "two.test:443")
	targetCheckStep(t, p, "one", "restore", "")
	targetCheckStep(t, p, "two", "stop", "")
	targetConfirm(t, admin, p)
	targetFinish(t, f)
	cur, err = current(f.db)
	settlementCheck(t, err)
	if len(cur.Plan.Routes) != 1 || cur.Plan.Routes[0].Port != 21001 || cur.Catalog.Services[1].Port != 0 {
		t.Fatalf("lost original allocation: %+v", cur.Plan.Routes)
	}
	cur.Catalog.Services = append(cur.Catalog.Services, spec.Service{ID: "occupied", TemplateID: "tpl", Target: "other.test:443", Port: 21002})
	submit(t, f.Server, cur.Catalog, cur.Revision)
	targetFinish(t, f)
	p = targetEdit(t, admin, false, "one.test:443")
	targetCheckStep(t, p, "two", "", "规划")
	targetCheckStep(t, p, "one", "stop", "")
	targetConfirm(t, admin, p)
	targetFinish(t, f)
	if last := targetCheck(t, admin, "").Last; last.State != "partial" {
		t.Fatal(last)
	}
}

func TestTargetPolicyAutoSelfserviceRevocation(t *testing.T) {
	f := newSettlementSite(t)
	guest := testConsole(t, f.Server)
	admin := guest.login(t)
	uid, user := paymentBuyer(t, f.Server, guest, "self-auto@example.test")
	grant := selfCommand{Action: "grant", Account: uid, Revision: 2, Grant: &selfGrant{Limit: 1, First: 21000, Last: 21002, Templates: []selfOption{{"tpl", "entry"}}, Destinations: []selfOption{{"dest", "exit"}}}}
	body, _ := json.Marshal(grant)
	admin.call(t, "POST /selfservice", string(body), 200)
	create := selfCommand{Action: "create", Name: "owned", Account: uid, Version: 1, Revision: 2, Port: 21001, Template: selfHandle(uid, "t", "tpl"), Destination: selfHandle(uid, "d", "dest")}
	body, _ = json.Marshal(create)
	user.call(t, "POST /portal/selfservice", string(body), 200)
	targetFinish(t, f)
	p := targetEdit(t, admin, true, "dest.test:443")
	id := p.Services[0].ID
	targetCheckStep(t, p, id, "stop", "")
	targetConfirm(t, admin, p)
	targetFinish(t, f)
	p = targetEdit(t, admin, true)
	targetCheckStep(t, p, id, "restore", "")
	targetConfirm(t, admin, p)
	body, _ = json.Marshal(selfCommand{Account: uid, Action: "disable", Revision: p.Revision, Version: 2})
	admin.call(t, "POST /selfservice", string(body), 200)
	f.ack(t, "ix")
	if last := targetCheck(t, admin, "").Last; last.State != "rolling_back" || !strings.Contains(last.Error, "自助授权") {
		t.Fatal(last)
	}
	targetFinish(t, f)
	targetCheckStep(t, targetRetry(t, admin), id, "", "自助授权")
	grant.Revision, grant.Version = p.Revision, 3
	body, _ = json.Marshal(grant)
	admin.call(t, "POST /selfservice", string(body), 200)
	targetCheckStep(t, targetRetry(t, admin), id, "", "授权版本")
}

func TestTargetPolicyAutoMeteredHoldAndDebt(t *testing.T) {
	f, grant, _ := pausedMeteredSite(t)
	admin := testConsole(t, f.Server).login(t)
	f.adjust(t, grant.Account, 100)
	settlementCheck(t, f.meteredReconcile())
	finishMeteredChange(t, f)
	p := targetEdit(t, admin, true, "private.test:443")
	targetCheckStep(t, p, grant.Service, "stop", "")
	targetConfirm(t, admin, p)
	targetFinish(t, f)
	settlementCheck(t, f.meteredReconcile())
	currentGrant := func() *meteredGrant {
		g, err := meteredLoad(f.db)
		settlementCheck(t, err)
		return g[0]
	}
	if g := currentGrant(); !g.Paused || g.State != "paused" || g.Job != "" || g.End != "" {
		t.Fatal(g)
	}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		return saveBatch(tx, "a", spec.Batch{ID: identity.Random(), Usage: []spec.Usage{{
			Day: time.Now().UTC().Format(time.DateOnly), NodeID: "a", Role: "entry", ServiceID: grant.Service, ListenerID: grant.Entries["a"], RX: 2 << 30,
		}}})
	}))
	targetCheckStep(t, targetEdit(t, admin, true), grant.Service, "", "未结算")
	settlementCheck(t, f.meteredReconcile())
	if g := currentGrant(); g.Due != 200 {
		t.Fatal(g)
	}
	p = targetEdit(t, admin, true)
	targetCheckStep(t, p, grant.Service, "", "欠费")
	targetConfirm(t, admin, p)
	f.adjust(t, grant.Account, 200)
	settlementCheck(t, f.meteredReconcile())
	if d, err := active(f.db); err != nil || d.Job.ID != "" {
		t.Fatalf("billing bypassed hold: %v %v", d.Job, err)
	}
	p = targetRetry(t, admin)
	targetCheckStep(t, p, grant.Service, "restore", "")
	targetConfirm(t, admin, p)
	f.adjust(t, grant.Account, -100)
	d, err := active(f.db)
	settlementCheck(t, err)
	f.ack(t, d.Job.Nodes[0])
	if last := targetCheck(t, admin, "").Last; last.State != "rolling_back" || !strings.Contains(last.Error, "余额") {
		t.Fatal(last)
	}
	targetFinish(t, f)
	f.adjust(t, grant.Account, 100)
	targetConfirm(t, admin, targetRetry(t, admin))
	targetFinish(t, f)
	if g := currentGrant(); g.Paused || g.State != "active" {
		t.Fatal(g)
	}
}

func TestTargetPolicyAutoExpiredAndChangedBinding(t *testing.T) {
	f := newSettlementSite(t)
	admin := testConsole(t, f.Server).login(t)
	cur, err := current(f.db)
	settlementCheck(t, err)
	c := cur.Catalog
	c.Services = []spec.Service{
		{ID: "expired", TemplateID: "tpl", Target: "dest.test:443", Limits: &spec.ServiceLimits{ExpiresAt: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)}},
		{ID: "changed", TemplateID: "tpl", Target: "dest.test:443"},
	}
	submit(t, f.Server, c, cur.Revision)
	targetFinish(t, f)
	targetConfirm(t, admin, targetEdit(t, admin, false, "dest.test:443"))
	targetFinish(t, f)
	cur, err = current(f.db)
	settlementCheck(t, err)
	cur.Catalog.Services[1].Target = "other.test:443"
	submit(t, f.Server, cur.Catalog, cur.Revision)
	p := targetEdit(t, admin, false)
	targetCheckStep(t, p, "expired", "", "到期")
	if len(p.Services) != 1 {
		t.Fatal(p)
	}
	targetConfirm(t, admin, p)
	if last := targetCheck(t, admin, "").Last; last.State != "skipped" {
		t.Fatal(last)
	}
}
