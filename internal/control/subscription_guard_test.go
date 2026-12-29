package control

import (
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// 直接创建升级前的记录。套餐没有绑定摘要，账号和套餐都已禁用。
func subscriptionGuardDB(t *testing.T) *persist.Store {
	t.Helper()
	db, err := persist.Open(t.TempDir(), "guard", commerceSchema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err = db.Exec(`INSERT INTO commerce_accounts(id,email,password,enabled,invite,created)
		VALUES('buyer','buyer@local.test',X'01',0,'invite',1);
		INSERT INTO commerce_plans VALUES('plan',0,'{}');
		INSERT INTO commerce_subscriptions VALUES('buyer','plan','cs-sold',1)`); err != nil {
		t.Fatal(err)
	}
	return db
}

func guardCatalog() spec.Catalog {
	const target = "private.example:443"
	return spec.Catalog{
		Nodes: []spec.Node{
			{ID: "entry", Address: "192.0.2.5", Pool: "20000-20100"},
			{ID: "ix", Address: "192.0.2.6", Pool: "30000-30100", ReachableFrom: map[string]string{"entry": "10.0.0.1"}},
			{ID: "other", Address: "192.0.2.7", Pool: "40000-40100"},
		},
		Destinations: []spec.Destination{{ID: "fixed", Name: "固定落地", Target: target}},
		Mappings:     []spec.Mapping{{ID: "vendor", Endpoint: "vendor.example:443", Protocol: "tcp", Target: target, Confirmed: true, Sources: []string{"ix"}}},
		Templates: []spec.Template{{ID: "tpl", Driver: "native", Protocol: "tcp", Allow: []string{"192.0.2.1"},
			Paths: []spec.Path{{Entry: "entry", Hops: []string{"ix"}, Mapping: "vendor"}}}},
		Services: []spec.Service{
			{ID: "cs-sold", Owner: "portal-buyer", TemplateID: "tpl", DestinationID: "fixed", Target: target, Limits: &spec.ServiceLimits{ExpiresAt: "1970-01-01T00:00:01Z"}},
			{ID: "cs-ordinary", Owner: "team", TemplateID: "tpl", Target: target},
		},
	}
}

func wantSubscriptionConflict(t *testing.T, err error) {
	t.Helper()
	var f *fail
	if !errors.As(err, &f) || f.code != 409 || !strings.Contains(f.msg, "订阅") {
		t.Fatalf("期望订阅冲突，实际为 %v", err)
	}
}

func TestSubscriptionGuardLegacy(t *testing.T) {
	db, old := subscriptionGuardDB(t), guardCatalog()
	for name, edit := range map[string]func(*spec.Catalog){
		"删除":     func(c *spec.Catalog) { c.Services = c.Services[1:] },
		"复制覆盖":   func(c *spec.Catalog) { c.Services = append(c.Services, c.Services[0]) },
		"改名":     func(c *spec.Catalog) { c.Services[0].Name = "new" },
		"修改归属":   func(c *spec.Catalog) { c.Services[0].Owner = "other" },
		"手动启停":   func(c *spec.Catalog) { c.Services[0].Disabled = true },
		"修改期限":   func(c *spec.Catalog) { c.Services[0].Limits.ExpiresAt = "" },
		"端口":     func(c *spec.Catalog) { c.Services[0].Port = 20001 },
		"重定向落地":  func(c *spec.Catalog) { c.Destinations[0].Target = "other.test:443" },
		"删除落地":   func(c *spec.Catalog) { c.Destinations = nil },
		"模板白名单":  func(c *spec.Catalog) { c.Templates[0].Allow[0] = "0.0.0.0/0" },
		"替换中转":   func(c *spec.Catalog) { c.Templates[0].Paths[0].Hops[0] = "other" },
		"商家映射":   func(c *spec.Catalog) { c.Mappings[0].Endpoint = "other.test:443" },
		"商家允许来源": func(c *spec.Catalog) { c.Mappings[0].Sources = nil },
		"入口地址":   func(c *spec.Catalog) { c.Nodes[0].Address = "changed.test" },
		"入口池":    func(c *spec.Catalog) { c.Nodes[0].Pool = "30000-30100" },
		"中转排除":   func(c *spec.Catalog) { c.Nodes[1].Excluded = []int{30000} },
		"中转分源地址": func(c *spec.Catalog) { c.Nodes[1].ReachableFrom["entry"] = "10.0.0.2" },
		"NAT":    func(c *spec.Catalog) { c.Nodes[0].NAT = []spec.PortMap{{Port: 20000, External: 21000}} },
	} {
		t.Run(name, func(t *testing.T) {
			next := guardCatalog()
			edit(&next)
			wantSubscriptionConflict(t, guardSubscriptions(db, old, next))
		})
	}

	// 同模板、类似 ID 前缀的非订阅线路可正常编辑、删除和调整顺序。
	next := guardCatalog()
	next.Services[1].Port = 20001
	next.Nodes[0].Name = "新名称"
	next.Nodes[2].Address = "elsewhere.test"
	slices.Reverse(next.Services)
	slices.Reverse(next.Nodes)
	if err := guardSubscriptions(db, old, next); err != nil {
		t.Fatal(err)
	}
	next.Services = next.Services[1:]
	if err := guardSubscriptions(db, old, next); err != nil {
		t.Fatal(err)
	}
	if err := guardSubscriptions(db, next, old); err != nil {
		t.Fatalf("不能创建普通 cs- 线路 %v", err)
	}
	// 升级前已被误删的 ID 不能复用，同时不应冻结其他线路。
	missing := guardCatalog()
	missing.Services = missing.Services[1:]
	wantSubscriptionConflict(t, guardSubscriptions(db, missing, old))
	if err := guardSubscriptions(db, missing, spec.Catalog{}); err != nil {
		t.Fatal(err)
	}
}

func TestSubscriptionGuardShared(t *testing.T) {
	db := subscriptionGuardDB(t)
	if _, err := db.Exec(`UPDATE commerce_subscriptions SET expires=0;
		INSERT INTO commerce_plans VALUES('second',0,'{}');
		INSERT INTO commerce_subscriptions VALUES('buyer','second','legacy-id',1)`); err != nil {
		t.Fatal(err)
	}
	// 另一条旧线路已被误改归属且没有 cs- 前缀，仍按订阅表保护共享资源。
	old, next := guardCatalog(), guardCatalog()
	for _, c := range []*spec.Catalog{&old, &next} {
		c.Services[0].Disabled = true
		c.Services[1].ID = "legacy-id"
	}
	next.Services = next.Services[1:]
	if err := guardSubscriptions(db, old, next); err != nil {
		t.Fatal(err)
	}
	next.Templates[0].Allow[0] = "192.0.2.8"
	wantSubscriptionConflict(t, guardSubscriptions(db, old, next))
}

func TestSubscriptionGuardPolicy(t *testing.T) {
	db := subscriptionGuardDB(t)
	old, next := guardCatalog(), guardCatalog()
	for _, c := range []*spec.Catalog{&old, &next} {
		c.Templates[0].Paths = []spec.Path{{Entry: "entry"}}
		c.Templates[0].Driver = "gost"
		c.Templates[0].Policy = &spec.ExitPolicy{Strategy: "failover", Exits: []string{"ix", "other"}}
	}
	next.Nodes[2].Bind = "10.0.0.22"
	wantSubscriptionConflict(t, guardSubscriptions(db, old, next))
}

func TestSubscriptionGuardSettlement(t *testing.T) {
	db, old := subscriptionGuardDB(t), guardCatalog()
	old.Services[0].Disabled = true
	changed := guardCatalog()
	changed.Services[0].Disabled = true
	changed.Nodes[1].Address = "elsewhere.test"
	// 旧版本中手动禁用或仅收到下线回执，都不能提前解锁。
	wantSubscriptionConflict(t, guardSubscriptions(db, old, changed))
	if _, err := db.Exec("UPDATE commerce_subscriptions SET expires=0"); err != nil {
		t.Fatal(err)
	}
	if err := guardSubscriptions(db, old, changed); err != nil {
		t.Fatal(err)
	}
	wantSubscriptionConflict(t, guardSubscriptions(db, old, guardCatalog()))
	if err := guardSubscriptions(db, old, spec.Catalog{}); err != nil {
		t.Fatal(err)
	}
	wantSubscriptionConflict(t, guardSubscriptions(db, spec.Catalog{}, guardCatalog()))
	// 模拟已有停用记录重新购买和首次开通的结算窗口。
	if _, err := db.Exec("INSERT INTO commerce_orders(" + commerceOrderFields + ",digest) VALUES('o','buyer','plan','cs-sold','purchase',0,10,1,'pending',0,'d')"); err != nil {
		t.Fatal(err)
	}
	wantSubscriptionConflict(t, guardSubscriptions(db, old, changed))
	if _, err := db.Exec("DELETE FROM commerce_subscriptions"); err != nil {
		t.Fatal(err)
	}
	wantSubscriptionConflict(t, guardSubscriptions(db, guardCatalog(), spec.Catalog{}))
	if _, err := db.Exec("UPDATE commerce_orders SET state='failed'"); err != nil {
		t.Fatal(err)
	}
	if err := guardSubscriptions(db, guardCatalog(), spec.Catalog{}); err != nil {
		t.Fatal(err)
	}
}

func TestSubscriptionGuardPreviewAndApply(t *testing.T) {
	s, c := fixture(t)
	s.stop()
	s.workers.Wait()
	c.Destinations = []spec.Destination{{ID: "dst", Name: "固定落地", Target: "fixed.test:443"}}
	c.Templates = []spec.Template{{ID: "t", Driver: "native", Protocol: "tcp", Paths: []spec.Path{{Entry: "ix"}}, Allow: []string{"192.0.2.5"}}}
	base := submit(t, s, c, 1).Revision
	peer := join(t, s, "ix")
	ack := func(a *spec.Assignment) *spec.Assignment {
		t.Helper()
		report := spec.Report{Status: spec.NodeStatus{ID: "ix", Drivers: []string{"native", "limits-v1"}}}
		if a != nil {
			report.Applied, report.Operation = a.Generation, a.Operation
		}
		r, err := s.exchange(peer, report)
		if err != nil {
			t.Fatal(err)
		}
		return r.Target
	}
	ack(nil)
	var user, plan string
	order := func(kind string) {
		t.Helper()
		if err := s.db.Update(func(tx *sql.Tx) error {
			if user == "" {
				var err error
				user, err = commerceCreate(tx, "buyer@local.test", []byte("x"), "")
				if err != nil {
					return err
				}
				p, err := commerceOffer(tx, commercePlan{Name: "订阅", Template: "t", Destination: "dst", Days: 10})
				if err != nil {
					return err
				}
				plan = p.(commercePlan).ID
			}
			_, _, version, err := readSubscription(tx, user, plan)
			if err != nil {
				return err
			}
			_, err = commercePurchaseTx(tx, user, commercePurchase{Plan: plan, Key: identity.Random(), Version: version}, kind)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		a := ack(nil)
		if a == nil || (len(a.Listeners) == 0) != (kind == "stop") {
			t.Fatalf("意外的节点下发 %s %+v", kind, a)
		}
		ack(a)
		if err := s.commerceReconcile(); err != nil {
			t.Fatal(err)
		}
	}
	order("gift")
	sold, err := current(s.db)
	if err != nil {
		t.Fatal(err)
	}
	for _, actor := range []string{"admin", "key"} {
		_, err = s.preview(actor, sold.Revision, c, nil)
		wantSubscriptionConflict(t, err)
		_, err = s.preview(actor, 0, spec.Catalog{}, &base)
		wantSubscriptionConflict(t, err)
	}
	// 即使缓存中有不安全的旧预览，应用事务仍须拒绝。
	p, err := s.preview("admin", sold.Revision, sold.Catalog, nil)
	if err != nil {
		t.Fatal(err)
	}
	stale := s.plans[p.ID]
	stale.next.Catalog = c
	s.plans[p.ID] = stale
	_, err = s.apply("admin", p.ID)
	wantSubscriptionConflict(t, err)
	order("stop")
	_, err = s.preview("admin", 0, spec.Catalog{}, &sold.Revision)
	wantSubscriptionConflict(t, err)
	stopped, err := current(s.db)
	if err != nil {
		t.Fatal(err)
	}
	// 清理停用线路后复购会替换订阅表中的 ID。再次停用后回退到
	// 第一次购买的历史版本，也不允许绕过商城恢复当时的监听。
	submit(t, s, c, stopped.Revision)
	order("gift")
	order("stop")
	stopped, err = current(s.db)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.Catalog.Services[0].ID == sold.Catalog.Services[0].ID {
		t.Fatal("清理后复购未生成独立线路")
	}
	_, err = s.preview("admin", 0, spec.Catalog{}, &sold.Revision)
	wantSubscriptionConflict(t, err)
	stopped.Catalog.Destinations[0].Target = "updated.test:443"
	if j := submit(t, s, stopped.Catalog, stopped.Revision); j.Status != "succeeded" {
		t.Fatal(j)
	}
}
