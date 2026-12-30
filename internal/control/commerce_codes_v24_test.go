package control

import (
	"database/sql"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func TestCommerceTargetBalanceV24(t *testing.T) {
	f := newInventorySite(t)
	read := func(target int64) commerceCommand {
		t.Helper()
		raw, _ := f.admin.call(t, "GET /commerce/state", "", 200)
		view := accessRead[struct {
			Accounts []struct {
				ID    string
				Cents int64
				Seq   int64 `json:"balance_seq"`
			}
		}](t, raw)
		for _, a := range view.Accounts {
			if a.ID == f.sponsor {
				return commerceCommand{Action: "set_balance", Key: identity.Random(), Account: a.ID, Text: "核对余额", Target: &target, ExpectedBalance: &a.Cents, ExpectedSeq: &a.Seq}
			}
		}
		t.Fatal("missing account")
		return commerceCommand{}
	}
	path := "/commerce/action"
	a, b := read(0), read(321)
	inventoryPost(t, f.bob, "/portal/action", a, 403)
	i := inventoryRace(t, path, [2]webClient{f.admin, f.admin}, [2]any{a, b})
	winner := []commerceCommand{a, b}[i]
	f.expect(t, *winner.Target, "SELECT cents FROM commerce_accounts WHERE id=?", f.sponsor)
	stale := read(801)
	f.adjust(t, f.sponsor, 25)
	inventoryPost(t, f.admin, path, winner, 200)
	f.expect(t, *winner.Target+25, "SELECT cents FROM commerce_accounts WHERE id=?", f.sponsor)
	f.adjust(t, f.sponsor, -25)
	inventoryPost(t, f.admin, path, stale, 409)
	winner.Text = "changed"
	inventoryPost(t, f.admin, path, winner, 409)
	inventoryPost(t, f.admin, path, read(900), 200)
	inventoryPost(t, f.admin, path, read(0), 200)
	f.expect(t, 0, "SELECT cents FROM commerce_accounts WHERE id=?", f.sponsor)
	invalid := read(-1)
	inventoryPost(t, f.admin, path, invalid, 422)
	invalid = read(300)
	invalid.ExpectedSeq = nil
	inventoryPost(t, f.admin, path, invalid, 422)
}

func TestCommerceDiscountV24(t *testing.T) {
	f := newDirectSite(t, true)
	f.offer(t, "active", 3)
	req := voucherRequest{Key: identity.Random(), Name: "每单立减", Kind: "discount", Amount: 31, Fixed: true, Plan: f.plan, PlanVersion: 1, Uses: 2, PerAccount: new(2), Count: 1, Expires: time.Now().Add(time.Hour).Unix()}
	raw := voucherIssue(t, f.inventorySite, req).Codes[0]
	if commercePre24Rollback(f.db) == nil {
		t.Fatal("older controller could misread fixed discount")
	}
	preview := map[string]any{"coupon": raw, "account": f.user, "plan": f.plan, "subscription_version": "0"}
	check := func(code int) []byte { return inventoryPost(t, f.alice, "/portal/codes/discount", preview, code) }
	if got := accessRead[map[string]int64](t, check(200)); got["due"] != 69 || got["discount"] != 31 {
		t.Fatal(got)
	}
	warnings, err := RollbackWarnings(f.db)
	settlementCheck(t, err)
	if !strings.Contains(strings.Join(warnings, "/"), "抵扣条件") {
		t.Fatal("missing compatibility warning", warnings)
	}
	other := f.plan
	f.offer(t, "active", 1)
	preview["plan"] = f.plan
	check(409)
	f.plan = other
	preview["plan"] = other
	inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "settings", Settings: commerceSettings{DiscountsDisabled: true}}, 200)
	check(409)
	req.Key = identity.Random()
	inventoryPost(t, f.admin, "/commerce/codes/issue", req, 409)
	inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "settings"}, 200)
	buy := inventoryPurchase(f.user, f.plan, "0")
	buy.Coupon = raw
	order := accessRead[commerceOrder](t, inventoryPost(t, f.alice, "/portal/action", buy, 200))
	if order.Charged != 69 || voucherGet(t, f.inventorySite, raw).Remaining != 1 {
		t.Fatal("wrong debit")
	}
	settlementCheck(t, f.cancel("admin", order.ID))
	f.finish(t)
	inventoryPost(t, f.alice, "/portal/action", buy, 200)
	if voucherGet(t, f.inventorySite, raw).Remaining != 2 {
		t.Fatal("failed order did not release exactly once")
	}
	f.expect(t, commerceMaxCents-200, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	for range 2 {
		_, _, ver := f.sub(t)
		buy.SubscriptionVersion = ver
		buy.Key = identity.Random()
		inventoryPost(t, f.alice, "/portal/action", buy, 200)
		f.finish(t)
	}
	_, _, ver := f.sub(t)
	preview["subscription_version"] = ver
	check(409)
	req.Uses = 0
	req.Fixed = false
	req.Amount = 2500
	req.PerAccount = new(0)
	req.Key = identity.Random()
	unlimited := voucherIssue(t, f.inventorySite, req).Codes[0]
	for range 3 {
		_, _, ver = f.sub(t)
		buy.SubscriptionVersion = ver
		buy.Coupon = unlimited
		buy.Key = identity.Random()
		got := accessRead[commerceOrder](t, inventoryPost(t, f.alice, "/portal/action", buy, 200))
		if got.Charged != 75 {
			t.Fatal("wrong percentage", got)
		}
		f.finish(t)
	}
	if voucherGet(t, f.inventorySite, unlimited).Remaining != 1 {
		t.Fatal("unlimited sentinel changed")
	}
	req.Key = identity.Random()
	req.Amount = 12000
	req.Fixed = true
	req.PerAccount = nil
	preview["coupon"] = voucherIssue(t, f.inventorySite, req).Codes[0]
	_, _, ver = f.sub(t)
	preview["subscription_version"] = ver
	if got := accessRead[map[string]int64](t, check(200)); got["due"] != 0 || got["discount"] != 100 {
		t.Fatal("discount exceeded subtotal", got)
	}
}

func TestCommerceDiscountDirectReleaseV24(t *testing.T) {
	f := newDirectSite(t, true)
	f.offer(t, "active", 2)
	req := voucherRequest{Key: identity.Random(), Name: "直付测试", Kind: "discount", Amount: 7, Fixed: true, Plan: f.plan, PlanVersion: 1, Uses: 0, PerAccount: new(1), Count: 1, Expires: time.Now().Add(time.Hour).Unix()}
	raw := voucherIssue(t, f.inventorySite, req).Codes[0]
	p := f.quote(t, f.alice, f.user, "0", raw)
	id := f.order(t, f.alice, p)
	d := f.metadata(t, id)
	if d.Price.Cents != 93 {
		t.Fatal("direct quote", d.Price)
	}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		if _, _, e := applyDiscount(tx, f.user, f.plan, identity.Hash(raw), 100, ""); e == nil {
			t.Fatal("reservation not counted")
		}
		return nil
	}))
	settlementCheck(t, f.expirePayments(time.Now().Add(24*time.Hour).Unix()))
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		due, _, err := applyDiscount(tx, f.user, f.plan, identity.Hash(raw), 100, "")
		if due != 93 {
			t.Fatal("did not release use", due)
		}
		if err != nil {
			return err
		}
		return releaseOrderCode(tx, d.Business.Order)
	}))
}

func TestCommerceGoogleInvitationV24(t *testing.T) {
	f := newInventorySite(t)
	policy, e := accessPolicy(f.db)
	settlementCheck(t, e)
	policy.GoogleRegistration = true
	settlementCheck(t, persist.Save(f.db, accessPolicyKey, policy))
	settlementCheck(t, persist.Save(f.db, "commerce-config", commerceSettings{Registration: true}))
	invite := commissionCmd("invite")
	invite.Account, invite.Revision, invite.Label = f.sponsor, 1, "Google 新户"
	receipt := accessRead[commissionReceipt](t, inventoryPost(t, f.bob, portalCommission, invite, 200))
	flow := externalFlow{Provider: "google", Subject: "synthetic-oidc-signup", Signup: true, Email: "synthetic@example.test", Expires: time.Now().Add(time.Minute), Policy: policy.Revision}
	input := loginRequest{Signup: true, Password: accessPassword, Invite: receipt.ID}
	settlementCheck(t, f.finishGoogleSignup(httptest.NewRecorder(), flow, input))
	var account, sponsor string
	var enabled bool
	settlementCheck(t, f.db.QueryRow("SELECT account FROM external_links WHERE provider=? AND subject=?", flow.Provider, flow.Subject).Scan(&account))
	settlementCheck(t, f.db.QueryRow("SELECT enabled,sponsor FROM commerce_accounts WHERE id=?", account).Scan(&enabled, &sponsor))
	if !enabled || sponsor != f.sponsor {
		t.Fatal("Google signup attribution missing")
	}
	if e = f.finishGoogleSignup(httptest.NewRecorder(), flow, input); e == nil {
		t.Fatal("identity claimed twice")
	}
}

func TestCommerceInvitationV24(t *testing.T) {
	f := newInventorySite(t)
	change := commissionCmd("invite_limit")
	change.Account = f.sponsor
	change.Revision = 1
	change.InviteLimit = new(1)
	inventoryPost(t, f.bob, portalCommission, change, 403)
	inventoryPost(t, f.admin, adminCommission, change, 200)
	invite := commissionCmd("invite")
	invite.Account, invite.Revision, invite.Label = f.sponsor, 2, "测试活动"
	receipt := accessRead[commissionReceipt](t, inventoryPost(t, f.bob, portalCommission, invite, 200))
	invite.Key = identity.Random()
	invite.Revision++
	inventoryPost(t, f.bob, portalCommission, invite, 409)
	qr := map[string]string{"account": f.sponsor, "invite": receipt.ID}
	generated := accessRead[struct {
		URL    string
		Matrix [][]bool
	}](t, inventoryPost(t, f.bob, portalCommission+"/qr", qr, 200))
	if generated.URL != strings.TrimSuffix(f.bob.base, "/api/v2")+"/portal#invite="+receipt.ID || len(generated.Matrix) < 29 {
		t.Fatal("wrong referral QR")
	}
	qr["account"] = f.user
	inventoryPost(t, f.alice, portalCommission+"/qr", qr, 403)
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		account, e := commerceCreate(tx, "referral@example.test", []byte("synthetic"), receipt.ID)
		if e != nil {
			return e
		}
		var enabled bool
		var sponsor string
		if e = tx.QueryRow("SELECT enabled,sponsor FROM commerce_accounts WHERE id=?", account).Scan(&enabled, &sponsor); e != nil {
			return e
		}
		if sponsor != f.sponsor {
			t.Fatal("sponsor mismatch")
		}
		return nil
	}))
	revoke := commissionCmd("revoke")
	revoke.ID, revoke.Account, revoke.Revision = receipt.ID, f.sponsor, 3
	inventoryPost(t, f.bob, portalCommission, revoke, 200)
	qr["account"] = f.sponsor
	inventoryPost(t, f.bob, portalCommission+"/qr", qr, 422)
	invite.Revision = 4
	inventoryPost(t, f.bob, portalCommission, invite, 200)
	var m commissionMember
	settlementCheck(t, persist.Load(f.db, commissionProfile(f.sponsor), &m))
	if len(m.Invites) != 2 || m.Invites[0].Active {
		t.Fatal("slot not released")
	}
}
