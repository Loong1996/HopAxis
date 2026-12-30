package control

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// 在临时数据库模拟确认与节点回执的先后顺序。
func TestAccountAcceptanceRenewalConfirmation(t *testing.T) {
	for _, tc := range []struct{ change, action string }{
		{"renew", "purchase"}, {"renew", "stop"}, {"renew", "gift"}, {"pack", "purchase"}, {"pack", "stop"}, {"pack", "gift"},
	} {
		t.Run(tc.change+"_then_"+tc.action, func(t *testing.T) {
			action := tc.action
			f, admin, user, cmd := renewalFixture(t)
			if tc.change == "renew" {
				renewalPost(t, user, cmd, 200)
			}
			// 弹窗绑定真实页面看到的账户、套餐和订阅版本。
			var raw []byte
			if action == "purchase" {
				raw, _ = user.call(t, "GET /portal/state", "", 200)
			} else {
				raw, _ = admin.call(t, "GET /commerce/state", "", 200)
			}
			var state struct{ Subscriptions []struct{ Version string } }
			settlementCheck(t, json.Unmarshal(raw, &state))
			if len(state.Subscriptions) != 1 || state.Subscriptions[0].Version == "" || state.Subscriptions[0].Version == "0" {
				t.Fatal("订阅缺少确认版本")
			}
			body := fmt.Sprintf(`{"action":%q,"id":%q,"account":%q,"key":%q,"subscription_version":%q}`, action, cmd.Plan, cmd.Account, identity.Random(), state.Subscriptions[0].Version)
			r := httptest.NewRequest("POST", "/api/v2/commerce/action", strings.NewReader(body))
			actor := "admin"
			if action == "purchase" {
				r = httptest.NewRequest("POST", "/api/v2/portal/action", strings.NewReader(body))
				r.AddCookie(user.cookie)
				actor = cmd.Account
			}
			// 旧确认尚未提交时，另一笔交易已成功下发。加量不会改变到期时间。
			wantExpiry, wantBalance := cmd.Expires, commerceMaxCents-1200
			if tc.change == "renew" {
				settlementCheck(t, f.commerceRenewDue(t.Context(), func() time.Time { return time.Unix(cmd.Expires-3600, 0) }))
				wantExpiry += 86400
				wantBalance -= 1000
			} else {
				cmd.Action, cmd.Key = "pack", identity.Random()
				renewalPost(t, user, cmd, 200)
				wantBalance -= 90
			}
			f.ack(t, "a")
			settlementCheck(t, f.commerceReconcile())
			f.expect(t, wantExpiry, "SELECT expires FROM commerce_subscriptions WHERE account=?", f.user)
			f.expect(t, wantBalance, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
			before, err := current(f.db)
			settlementCheck(t, err)
			_, err = f.commerceAPI(r, actor)
			if failure, ok := err.(*fail); !ok || failure.code != 409 || !strings.Contains(failure.msg, "订阅已更新") {
				t.Fatalf("需要明确拒绝过期确认，实际 %v", err)
			}
			d, e := active(f.db)
			settlementCheck(t, e)
			if d.Job.ID != "" {
				t.Fatal("过期确认生成了下发任务")
			}
			after, err := current(f.db)
			settlementCheck(t, err)
			var expires, balance int64
			settlementCheck(t, f.db.QueryRow("SELECT expires FROM commerce_subscriptions WHERE account=?", f.user).Scan(&expires))
			settlementCheck(t, f.db.QueryRow("SELECT cents FROM commerce_accounts WHERE id=?", f.user).Scan(&balance))
			prev, next := before.Catalog.Services[0], after.Catalog.Services[0]
			if expires != wantExpiry || balance != wantBalance || next.Disabled || prev.Limits.QuotaBytes != next.Limits.QuotaBytes {
				t.Errorf("旧确认导致余额再扣 %d 分，到期 %d → %d，额度 %d → %d，停用=%t", wantBalance-balance, wantExpiry, expires, prev.Limits.QuotaBytes, next.Limits.QuotaBytes, next.Disabled)
			}
		})
	}
}

func TestAccountAcceptanceRenewalNotice(t *testing.T) {
	f, _, user, cmd := renewalFixture(t)
	renewalPost(t, user, cmd, 200)
	f.adjust(t, f.user, -commerceMaxCents+2200)
	user.call(t, "POST /portal/notices", fmt.Sprintf(`{"account":%q,"version":"0","action":"settings","settings":{"enabled":true,"balance_cents":0,"days":7,"percent":80}}`, f.user), 200)
	settlementCheck(t, f.commerceRenewDue(t.Context(), func() time.Time { return time.Unix(cmd.Expires-3600, 0) }))
	f.expect(t, 0, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders WHERE kind='renew' AND state='pending'")
	user.call(t, "GET /portal/state", "", 200)
	raw, _ := user.call(t, "GET /portal/notices?account="+f.user, "", 200)
	var inbox struct{ Items []customerNotice }
	settlementCheck(t, json.Unmarshal(raw, &inbox))
	for _, n := range inbox.Items {
		if n.Title == "自动续费余额不足" {
			t.Errorf("本期已全额预扣，仅等待节点确认，仍收到 %s %s", n.Title, n.Detail)
		}
	}
}

func TestAccountAcceptanceMeteredPause(t *testing.T) {
	f := newSettlementSite(t)
	cur, err := current(f.db)
	settlementCheck(t, err)
	c := cur.Catalog
	c.Templates[0].Meter = true
	c.Templates[0].Paths = []spec.Path{{Entry: "a"}}
	c.Services = []spec.Service{
		{ID: "first", TemplateID: "tpl", Target: "one.example:443", Disabled: true},
		{ID: "second", TemplateID: "tpl", Target: "two.example:443", Disabled: true},
	}
	submit(t, f.Server, c, cur.Revision)
	f.adjust(t, f.sponsor, 100)
	grant := func(account, service string) string {
		t.Helper()
		cur, e := current(f.db)
		settlementCheck(t, e)
		settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
			_, e := meteredChange(tx, meteredCommand{Action: "grant", Key: identity.Random(), Account: account, Service: service, Revision: cur.Revision, Rate: meteredRate{Price: 100, Multiplier: 1000}})
			return e
		}))
		f.ack(t, "a")
		settlementCheck(t, f.meteredReconcile())
		cur, e = current(f.db)
		settlementCheck(t, e)
		for _, route := range cur.Plan.Routes {
			if route.ServiceID == service {
				return route.Endpoint
			}
		}
		t.Fatal("开通后没有入口")
		return ""
	}
	first := grant(f.sponsor, "first")
	gs, err := meteredLoad(f.db)
	settlementCheck(t, err)
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		return saveBatch(tx, "a", spec.Batch{ID: identity.Random(), Usage: []spec.Usage{{
			Day: time.Now().UTC().Format(time.DateOnly), NodeID: "a", Role: "entry", ServiceID: "first", ListenerID: gs[0].Entries["a"], RX: 1 << 30,
		}}})
	}))
	settlementCheck(t, f.meteredReconcile())
	f.ack(t, "a")
	settlementCheck(t, f.meteredReconcile())
	gs, err = meteredLoad(f.db)
	settlementCheck(t, err)
	if gs[0].State != "paused" || gs[0].End != "" {
		t.Fatalf("预期临时暂停，实际为 %+v", gs[0])
	}
	second := grant(f.user, "second")
	if first == second {
		t.Errorf("甲的授权仅暂停，乙的不同落地已接管同一 TCP 入口 %s，两个账户使用相同来源白名单", first)
	}
}
