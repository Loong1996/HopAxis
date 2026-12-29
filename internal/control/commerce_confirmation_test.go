package control

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func commerceConfirmationFixture(t *testing.T) (*Server, spec.Catalog, int64) {
	t.Helper()
	s, c := fixture(t)
	c.Destinations = []spec.Destination{{ID: "dest", Name: "测试落地", Target: "before.example:443"}}
	c.Templates = []spec.Template{{ID: "tpl", Name: "测试模板", Driver: "native", Protocol: "tcp", Allow: []string{"10.1.0.1"}, Paths: []spec.Path{{Entry: "ix"}}}}
	j := submit(t, s, c, 1)
	return s, c, j.Revision
}

func TestCommerceAccountSwitch(t *testing.T) {
	s, _, _ := commerceConfirmationFixture(t)
	peer := join(t, s, "ix")
	if _, err := s.exchange(peer, spec.Report{Status: spec.NodeStatus{ID: "ix", Drivers: []string{"native", "limits-v1"}}}); err != nil {
		t.Fatal(err)
	}
	browser := testConsole(t, s)
	admin := browser.login(t)
	admin.call(t, "POST /commerce/action", `{"action":"settings","settings":{"withdrawal":true}}`, 200)
	var alice, bob, coupon, plan string
	err := s.db.Update(func(tx *sql.Tx) error {
		var err error
		alice, err = commerceCreate(tx, "alice@example.test", []byte("x"), "")
		if err != nil {
			return err
		}
		bob, err = commerceCreate(tx, "bob@example.test", []byte("x"), "")
		if err != nil {
			return err
		}
		// 当前 Cookie 的持有人具备购买和提现条件，不能靠余额不足拦下换号。
		if err = commerceMove(tx, bob, "commission/test", "commission", "返佣", 1000); err != nil {
			return err
		}
		credit, err := commerceMakeCode(tx, commerceCode{Kind: "credit", Amount: 100, Remaining: 1, Expires: time.Now().Unix() + 600})
		if err != nil {
			return err
		}
		coupon = credit.(map[string]string)["code"]
		offer, err := commerceOffer(tx, commercePlan{Name: "测试套餐", Template: "tpl", Destination: "dest", Days: 30, Price: 200, Public: true})
		if err != nil {
			return err
		}
		plan = offer.(commercePlan).ID
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	if err := s.commerceSession(w, bob); err != nil {
		t.Fatal(err)
	}
	browser.cookie = w.Result().Cookies()[0]
	commands := []map[string]any{
		{"action": "withdraw", "amount": 50, "key": identity.Random()},
		{"action": "redeem", "coupon": coupon},
		{"action": "purchase", "id": plan, "key": identity.Random(), "subscription_version": "0"},
	}
	send := func(cmd map[string]any, want int) {
		t.Helper()
		b, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		browser.call(t, "POST /portal/action", string(b), want)
	}
	before, _ := admin.call(t, "GET /commerce/state", "", 200)
	for _, cmd := range commands {
		send(cmd, 400)
		cmd["account"] = ""
		send(cmd, 400)
		cmd["account"] = alice
		send(cmd, 401)
	}
	after, _ := admin.call(t, "GET /commerce/state", "", 200)
	if !bytes.Equal(before, after) {
		t.Fatal("换号或缺少账户时不应更改余额、券码、流水、提现或订单")
	}
	for _, cmd := range commands {
		cmd["account"] = bob
		if cmd["action"] == "purchase" {
			delete(cmd, "subscription_version")
			send(cmd, 400)
			cmd["subscription_version"] = "0"
		}
		send(cmd, 200)
	}
}

func TestCommerceStaleOfferRevision(t *testing.T) {
	s, c, old := commerceConfirmationFixture(t)
	admin := testConsole(t, s).login(t)
	// 资源 ID 保持不变，管理员核对后另一个标签页改变了落地地址。
	c.Destinations[0].Target = "after.example:443"
	rev := submit(t, s, c, old).Revision
	action := func(cmd commerceCommand, want int) []byte {
		t.Helper()
		b, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		result, _ := admin.call(t, "POST /commerce/action", string(b), want)
		return result
	}
	before, _ := admin.call(t, "GET /commerce/state", "", 200)
	offer := commerceCommand{Action: "offer", Plan: commercePlan{Name: "测试套餐", Template: "tpl", Destination: "dest", Days: 30, Price: 200}}
	admin.call(t, "POST /commerce/action", `{"action":"offer"}`, 400)
	action(offer, 400)
	offer.Revision = &old
	action(offer, 409)
	after, _ := admin.call(t, "GET /commerce/state", "", 200)
	if !bytes.Equal(before, after) {
		t.Fatal("缺少或使用过期目录版本时不应发布套餐")
	}
	offer.Revision = &rev
	var plan commercePlan
	if err := json.Unmarshal(action(offer, 200), &plan); err != nil || plan.ID == "" {
		t.Fatalf("重新核对版本后未成功上架: %v", err)
	}
	listing := commerceCommand{Action: "listing", ID: plan.ID}
	action(listing, 200)
	listing.Enabled = true
	action(listing, 400)
	listing.Revision = &old
	action(listing, 409)
	listing.Revision = &rev
	action(listing, 200)
}
