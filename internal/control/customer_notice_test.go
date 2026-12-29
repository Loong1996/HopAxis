package control

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestCustomerNoticePortal(t *testing.T) {
	s, _ := fixture(t)
	var user, other string
	if err := s.db.Update(func(tx *sql.Tx) error {
		var err error
		user, err = commerceCreate(tx, "notice@example.test", []byte("test"), "")
		if err != nil {
			return err
		}
		other, err = commerceCreate(tx, "other@example.test", []byte("test"), "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	browser := testConsole(t, s)
	path := "GET /portal/notices?account=" + user
	const post = "POST /portal/notices"
	browser.call(t, path, "", 401)
	login := func(id string) {
		w := httptest.NewRecorder()
		if err := s.commerceSession(w, id); err != nil {
			t.Fatal(err)
		}
		browser.cookie = w.Result().Cookies()[0]
	}
	login(user)
	browser.call(t, path, "", 403, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") })
	browser.call(t, path, "", 401, func(r *http.Request) { r.Header.Set("Authorization", "Bearer key") })
	browser.call(t, "GET /portal/notices?account="+other, "", 401)
	browser.call(t, post, "{}", 415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	browser.call(t, post, "{}", 403, func(r *http.Request) { r.Header.Set("Origin", "https://other.test") })
	browser.call(t, post, `{"channel":"email"}`, 400)
	observe := func() int {
		t.Helper()
		raw, _ := browser.call(t, "GET /portal/state", "", 200)
		var result struct {
			Notices *struct{ Unread int } `json:"customer_notices"`
		}
		if err := json.Unmarshal(raw, &result); err != nil || result.Notices == nil {
			t.Fatalf("缺少站内通知摘要 %v", err)
		}
		return result.Notices.Unread
	}
	read := func() customerInbox {
		t.Helper()
		data, _ := browser.call(t, path, "", 200)
		var b customerInbox
		if err := json.Unmarshal(data, &b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	observe()
	b := read()
	if b.Settings.Enabled || len(b.Items) != 0 {
		t.Fatal("须主动开启")
	}
	send := func(cmd customerNoticeCommand, want int) {
		t.Helper()
		raw, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		browser.call(t, post, string(raw), want)
	}
	p := b.Settings
	p.Enabled = true
	cmd := customerNoticeCommand{Action: "settings", Account: user, Version: b.Version, Settings: &p}
	p.Percent = 101
	send(cmd, 422)
	p.Percent = 80
	send(cmd, 200)
	stale := read().Version
	if observe() != 1 {
		t.Fatal("未读数量未更新")
	}
	b = read()
	if b.unread() != 1 || b.Items[0].Kind != "balance" {
		t.Fatalf("unexpected %+v", b)
	}
	send(customerNoticeCommand{Action: "read_all", Account: user, Version: stale}, 409)
	single := customerNoticeCommand{Action: "read", Account: user, Version: b.Version, ID: b.Items[0].ID}
	login(other)
	send(single, 401)
	unrelated, _ := browser.call(t, "GET /portal/notices?account="+other, "", 200)
	if bytes.Contains(unrelated, []byte(single.ID)) {
		t.Fatal("跨账户泄漏")
	}
	login(user)
	send(single, 200)
	before := read()
	observe()
	if after := read(); after.unread() != 0 || len(after.Items) != 1 || after.Version != before.Version {
		t.Fatal("已读提醒被重新生成")
	}
	for i, delta := range []int64{1500, -1500} {
		if err := s.db.Update(func(tx *sql.Tx) error {
			return commerceMove(tx, user, fmt.Sprint("threshold/", i), "adjust", "test", delta)
		}); err != nil {
			t.Fatal(err)
		}
		observe()
	}
	b = read()
	if b.unread() != 1 || len(b.Items) != 2 {
		t.Fatal("恢复后再次低余额应提醒")
	}
	send(customerNoticeCommand{Action: "read_all", Account: user, Version: b.Version}, 200)
	p.Enabled = false
	cmd.Version = read().Version
	send(cmd, 200)
	observe()
	if got := read(); got.Settings.Enabled || got.unread() != 0 || len(got.Items) != 2 {
		t.Fatal("关闭应保留历史")
	}
}

func TestCustomerNoticeEvents(t *testing.T) {
	db, err := persist.Open(t.TempDir(), "notices", schema+commerceSchema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	err = db.Update(func(tx *sql.Tx) error {
		user, err := commerceCreate(tx, "sample@example.test", []byte("test"), "")
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		until := now.Add(48 * time.Hour).Unix()
		plan := commercePlan{ID: "p", Name: "月度", Limits: spec.ServiceLimits{QuotaBytes: 100}}
		body, _ := json.Marshal(plan)
		if _, err = tx.Exec("INSERT INTO commerce_plans VALUES(?,1,?)", plan.ID, body); err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT INTO commerce_subscriptions VALUES(?,?,?,?)", user, "p", "private-service", until); err != nil {
			return err
		}
		st := spec.NodeStatus{ID: "entry", LastSeen: &now, Limits: &spec.LimitReport{Entries: []spec.LimitUsage{{ServiceID: "private-service", UsedBytes: 160}, {ServiceID: "foreign", UsedBytes: 10000}}}}
		raw, _ := json.Marshal(st)
		if _, err = tx.Exec("INSERT INTO nodes(id,cert,status) VALUES(?,?,?)", "entry", "test", raw); err != nil {
			return err
		}
		cur := snapshot{Catalog: spec.Catalog{Services: []spec.Service{{ID: "private-service", Owner: "portal-" + user, Limits: &spec.ServiceLimits{QuotaBytes: 200, ExpiresAt: renewalExpiry(until)}}}}, Plan: spec.Plan{Routes: []spec.Route{{Entry: "entry", ServiceID: "private-service"}}}}
		if err = persist.Save(tx, meteredKey, []meteredGrant{{Account: "else", Name: "SECRET", Due: 2}, {ID: "own", Account: user, Name: "按量", Due: 120, State: "paused"}}); err != nil {
			return err
		}
		day := now.Format(time.DateOnly)
		if err = persist.Save(tx, "metered-orders/own", map[string]meteredOrder{day: {Gap: true}}); err != nil {
			return err
		}
		if err = persist.Save(tx, renewalBookKey, renewalBook{Plans: map[string]renewalRule{"p": {Auto: true}}, Choices: map[string]renewalChoice{user + "/p": {User: user, Plan: "p", Price: 1500, Expires: until, Service: "private-service"}}}); err != nil {
			return err
		}
		data := map[string]any{
			"accounts":      []map[string]any{{"id": user, "cents": int64(100)}},
			"plans":         []map[string]any{{"body": plan}},
			"subscriptions": []map[string]any{{"account": user, "plan": "p", "expires": until}},
			"orders":        []map[string]any{{"id": "o1", "account": user, "kind": "renew", "state": "failed"}, {"id": "o2", "account": user, "kind": "purchase", "state": "completed"}, {"id": "SECRET", "account": "else", "kind": "purchase", "state": "completed"}},
			"tickets":       []map[string]any{{"account": user, "id": "t", "updated": now.Unix(), "state": "answered", "subject": "SECRET"}, {"account": "else", "id": "SECRET", "state": "answered"}},
		}
		b := customerInbox{Settings: customerNoticeSettings{Enabled: true, Days: 7, Percent: 80}}
		if _, err = b.observe(tx, user, cur, data, now); err != nil {
			return err
		}
		got, _ := json.Marshal(b.Items)
		if len(b.Items) != 9 || bytes.Contains(got, []byte("SECRET")) || bytes.Contains(got, []byte("private-service")) || !bytes.Contains(got, []byte("80%")) {
			t.Fatalf("意外结果 %s", got)
		}
		if _, err = b.observe(tx, user, cur, data, now.Add(6*time.Minute)); err != nil {
			return err
		}
		if len(b.Items) != 9 {
			t.Fatal("重复提醒")
		}
		if _, err = b.observe(tx, user, cur, data, now.Add(49*time.Hour)); err != nil {
			return err
		}
		if b.Items[0].Title != "套餐已到期" {
			t.Fatal(b.Items)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCustomerNoticeBoundedHistory(t *testing.T) {
	now := time.Now().UTC()
	b := customerInbox{Settings: customerNoticeSettings{Enabled: true, Days: 7, Percent: 80}, Checked: now.Unix()}
	var orders []map[string]any
	for i := range 150 {
		orders = append(orders, map[string]any{"account": "alice", "kind": "renew", "state": "completed", "id": fmt.Sprint(i)})
	}
	data := map[string]any{
		"accounts": []map[string]any{{"id": "alice", "cents": int64(0)}},
		"orders":   orders,
	}
	if _, err := b.observe(nil, "alice", snapshot{}, data, now); err != nil || len(b.Items) != customerNoticeLimit {
		t.Fatalf("历史上限失效 %v %d", err, len(b.Items))
	}
	for i := range b.Items {
		b.Items[i].Read = true
	}
	if changed, err := b.observe(nil, "alice", snapshot{}, data, now); err != nil || changed || b.unread() != 0 {
		t.Fatalf("超出历史上限的旧订单被重新提醒 %v", err)
	}
}

func TestCustomerNoticeRenewalReservation(t *testing.T) {
	for _, finish := range []string{"commit", "refund"} {
		t.Run(finish, func(t *testing.T) {
			f, _, user, cmd := renewalFixture(t)
			renewalPost(t, user, cmd, 200)
			f.adjust(t, f.user, -commerceMaxCents+2200) // One renewal left.
			user.call(t, "POST /portal/notices", fmt.Sprintf(`{"account":%q,"version":"0","action":"settings","settings":{"enabled":true,"balance_cents":100,"days":7,"percent":80}}`, f.user), 200)
			settlementCheck(t, f.commerceRenewDue(t.Context(), func() time.Time { return time.Unix(cmd.Expires-3600, 0) }))
			f.expect(t, 0, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
			check := func(wantLow, wantFunds int) {
				t.Helper()
				user.call(t, "GET /portal/state", "", 200)
				raw, _ := user.call(t, "GET /portal/notices?account="+f.user, "", 200)
				var inbox customerInbox
				settlementCheck(t, json.Unmarshal(raw, &inbox))
				count := map[string]int{}
				for _, n := range inbox.Items {
					count[n.Title]++
				}
				if count["账户余额不足"] != wantLow || count["自动续费余额不足"] != wantFunds {
					t.Fatalf("unexpected balance notices: %v", count)
				}
			}
			check(1, 0) // The fixed threshold still applies to the available balance.
			if finish == "refund" {
				d, err := active(f.db)
				settlementCheck(t, err)
				settlementCheck(t, f.cancel("admin", d.Job.ID))
				check(1, 0)
			}
			f.ack(t, "a")
			settlementCheck(t, f.commerceReconcile())
			if finish == "refund" {
				f.expect(t, 1000, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
				check(1, 0)
				f.adjust(t, f.user, -1000)
				check(2, 0) // No second automatic attempt for the refunded term.
			} else {
				f.expect(t, cmd.Expires+86400, "SELECT expires FROM commerce_subscriptions WHERE account=?", f.user)
				check(1, 1) // The new term is also inside the seven-day window.
				check(1, 1)
			}
		})
	}
}
