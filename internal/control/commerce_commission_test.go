package control

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const adminCommission = "/commerce/commissions"
const portalCommission = "/portal/commissions"

func commissionCmd(action string) commissionCommand {
	return commissionCommand{Action: action, Key: identity.Random(), Confirm: true}
}
func newCommissionSite(t *testing.T) *directSite {
	f := newDirectSite(t, true)
	f.offer(t, "active", 2)
	f.configure(t, true, paymentTariff{Fee: true, Fixed: 10})
	material := make([]byte, 32)
	_, err := rand.Read(material)
	settlementCheck(t, err)
	file := filepath.Join(t.TempDir(), "private-key")
	settlementCheck(t, os.WriteFile(file, material, 0600))
	t.Setenv("HOPAXIS_COMMISSION_KEY_FILE", file)
	return f
}
func (f *directSite) commissionPolicy(t *testing.T, schedule string, days int, minimum int64) {
	t.Helper()
	cfg, e := commissionTermsFor(f.db)
	settlementCheck(t, e)
	cfg.Mode, cfg.BPS, cfg.Schedule, cfg.DelayDays, cfg.Minimum, cfg.Transfer, cfg.Withdraw = "online_cny", 1000, schedule, days, minimum, true, true
	c := commissionCmd("policy")
	c.Policy = &cfg
	inventoryPost(t, f.admin, adminCommission, c, 200)
	inventoryPost(t, f.admin, adminCommission, c, 200)
}
func (f *directSite) wallet(t *testing.T, available, pending, reserved int64) commissionWallet {
	t.Helper()
	w, e := commissionWalletFor(f.db, f.sponsor)
	settlementCheck(t, e)
	if w.Available != available || w.Reserved != reserved || w.Pending != pending {
		t.Fatalf("wallet %+v, want %d available %d pending %d reserved", w, available, pending, reserved)
	}
	return w
}
func (f *directSite) buyOnline(t *testing.T) string {
	t.Helper()
	_, _, version := f.sub(t)
	id := f.order(t, f.alice, f.quote(t, f.alice, f.user, version, ""))
	txid := identity.Random()
	f.approve(t, id, txid, 110)
	f.approve(t, id, txid, 110)
	f.finish(t)
	return id
}
func TestCommerceCommissionFreezeAndFirst(t *testing.T) {
	f := newCommissionSite(t)
	f.commissionPolicy(t, "first", 2, 5)
	first := f.order(t, f.alice, f.quote(t, f.alice, f.user, "0", ""))
	terms := f.metadata(t, first).Affiliate
	if terms == nil || terms.BPS != 1000 || terms.DelayDays != 2 || !terms.First {
		t.Fatal("commission quote not frozen")
	}
	rate := commissionCmd("rate")
	rate.BPS = new(int64)
	rate.Revision = 1
	rate.Account = f.sponsor
	inventoryPost(t, f.admin, adminCommission, rate, 200)
	f.approve(t, first, "test-first-receipt", 110)
	f.wallet(t, 0, 0, 0)
	f.finish(t)
	f.wallet(t, 0, 11, 0)
	f.approve(t, first, "test-first-receipt", 110)
	f.wallet(t, 0, 11, 0)
	firstOrder := f.metadata(t, first).Business.Order
	var earned commissionEarned
	settlementCheck(t, persist.Load(f.db, commissionEarnKey(firstOrder), &earned))
	if earned.Amount != 11 || earned.Basis != 110 || earned.State != "pending" || earned.Release-earned.Created != 2*86400 {
		t.Fatal("invalid confirmed basis")
	}
	check := func(at int64) {
		settlementCheck(t, f.db.Update(func(tx *sql.Tx) error { return matureCommissions(tx, at) }))
	}
	check(earned.Release - 1)
	f.wallet(t, 0, 11, 0)
	check(earned.Release)
	check(earned.Release)
	f.wallet(t, 11, 0, 0)
	zero := f.buyOnline(t)
	if f.metadata(t, zero).Affiliate.BPS != 0 {
		t.Fatal("personal zero treated as fallback")
	}
	f.wallet(t, 11, 0, 0)
	inherit := commissionCmd("rate")
	inherit.Account = f.sponsor
	inherit.Inherit = true
	inherit.Revision = 2
	inventoryPost(t, f.admin, adminCommission, inherit, 200)
	f.buyOnline(t)
	f.wallet(t, 11, 0, 0)
	f.commissionPolicy(t, "repeat", 0, 5)
	f.buyOnline(t)
	f.wallet(t, 22, 0, 0)
	_, _, version := f.sub(t)
	inventoryPost(t, f.alice, "/portal/action", inventoryPurchase(f.user, f.plan, version), 200)
	f.finish(t)
	f.expect(t, 0, "SELECT count(*) FROM commerce_ledger WHERE kind='commission'")
	f.wallet(t, 22, 0, 0)
}
func TestCommerceCommissionPayoutAndDebt(t *testing.T) {
	f := newCommissionSite(t)
	f.commissionPolicy(t, "repeat", 0, 5)
	id := f.buyOnline(t)
	w := f.wallet(t, 11, 0, 0)
	transfer := commissionCmd("transfer")
	transfer.Account, transfer.Amount, transfer.Revision = f.sponsor, 4, w.Sequence
	inventoryPost(t, f.alice, portalCommission, transfer, 401)
	inventoryPost(t, f.bob, portalCommission, transfer, 200)
	inventoryPost(t, f.bob, portalCommission, transfer, 200)
	transfer.Amount++
	inventoryPost(t, f.bob, portalCommission, transfer, 409)
	f.expect(t, 204, "SELECT cents FROM commerce_accounts WHERE id=?", f.sponsor)
	w = f.wallet(t, 7, 0, 0)
	c := commissionCmd("withdraw")
	c.Account, c.Amount, c.Revision, c.Recipient = f.sponsor, 4, w.Sequence, "synthetic-payout-private-987654321"
	inventoryPost(t, f.bob, portalCommission, c, 409)
	c.Amount = 6
	ack := accessRead[commissionReceipt](t, inventoryPost(t, f.bob, portalCommission, c, 200))
	inventoryPost(t, f.bob, portalCommission, c, 200)
	f.wallet(t, 1, 0, 6)
	var payout commissionPayout
	settlementCheck(t, persist.Load(f.db, commissionCaseKey(ack.ID), &payout))
	if strings.Contains(accessJSON(payout), "payout-private") || payout.Destination == "" {
		t.Fatal("unprotected payout")
	}
	list, _ := f.admin.call(t, "GET "+adminCommission, "", 200)
	if strings.Contains(string(list), "payout-private") || !strings.Contains(string(list), "321") {
		t.Fatal("payout masking")
	}
	op := commissionCmd("approve")
	op.ID, op.Account, op.Amount, op.Revision = ack.ID, f.sponsor, 6, 1
	inventoryPost(t, f.bob, portalCommission, op, 403)
	inventoryPost(t, f.admin, adminCommission, op, 200)
	inventoryPost(t, f.admin, adminCommission, op, 200)
	op.Key = identity.Random()
	inventoryPost(t, f.admin, adminCommission, op, 409)
	inspect := commissionCmd("reveal")
	inspect.ID, inspect.Account, inspect.Revision, inspect.Reason = ack.ID, f.sponsor, 2, "manual transfer review"
	inventoryPost(t, f.bob, portalCommission, inspect, 403)
	revealed := accessRead[map[string]string](t, inventoryPost(t, f.admin, adminCommission, inspect, 200))
	if revealed["value"] != c.Recipient {
		t.Fatal("incorrect destination")
	}
	paid := commissionCmd("paid")
	paid.Account, paid.ID, paid.Amount, paid.Revision = f.sponsor, ack.ID, 6, 2
	inventoryPost(t, f.admin, adminCommission, paid, 422)
	paid.Proof = "manual-QA-receipt-00098"
	inventoryPost(t, f.admin, adminCommission, paid, 200)
	inventoryPost(t, f.admin, adminCommission, paid, 200)
	f.wallet(t, 1, 0, 0)
	inspect.Revision = 3
	inventoryPost(t, f.admin, adminCommission, inspect, 403)
	inspect.Action = "evidence"
	if accessRead[map[string]string](t, inventoryPost(t, f.bob, portalCommission, inspect, 200))["value"] != paid.Proof {
		t.Fatal("receipt unavailable")
	}
	inspect.Account = f.user
	inventoryPost(t, f.alice, portalCommission, inspect, 404)
	status, _ := f.bob.call(t, "GET "+portalCommission+"?account="+f.sponsor, "", 200)
	if strings.Contains(string(status), paid.Proof) || strings.Contains(string(status), f.user) || strings.Contains(string(status), id) {
		t.Fatal("receipt or referred account disclosed")
	}
	order := f.metadata(t, id).Business.Order
	reverse := commissionCmd("reverse")
	reverse.ID, reverse.Revision, reverse.Reason = order, 1, "separate external refund confirmed in sandbox"
	inventoryPost(t, f.admin, adminCommission, reverse, 200)
	inventoryPost(t, f.admin, adminCommission, reverse, 200)
	reverse.Key = identity.Random()
	inventoryPost(t, f.admin, adminCommission, reverse, 409)
	f.wallet(t, -10, 0, 0)
	f.expect(t, 204, "SELECT cents FROM commerce_accounts WHERE id=?", f.sponsor)
	if f.metadata(t, id).Delivery != "completed" {
		t.Fatal("commission reversal changed payment delivery")
	}
	f.buyOnline(t)
	f.wallet(t, 1, 0, 0)
}
func TestCommerceCommissionInvitationsAndReject(t *testing.T) {
	f := newCommissionSite(t)
	f.commissionPolicy(t, "repeat", 0, 2)
	invite := commissionCmd("invite")
	invite.Account, invite.Revision, invite.Label = f.sponsor, 1, "Newsletter"
	code := accessRead[commissionReceipt](t, inventoryPost(t, f.bob, portalCommission, invite, 200))
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		uid, e := commerceCreate(tx, "invited@test.example", []byte("x"), code.ID)
		if e != nil {
			return e
		}
		var enabled bool
		var sponsor string
		if e = tx.QueryRow("SELECT enabled,sponsor FROM commerce_accounts WHERE id=?", uid).Scan(&enabled, &sponsor); e != nil {
			return e
		}
		if !enabled || sponsor != f.sponsor {
			t.Fatal("wrong referral owner")
		}
		return nil
	}))
	remove := commissionCmd("revoke")
	remove.ID, remove.Account, remove.Revision = code.ID, f.sponsor, 2
	inventoryPost(t, f.bob, portalCommission, remove, 200)
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		if _, e := commerceCreate(tx, "again@test.example", []byte("x"), code.ID); e == nil {
			t.Fatal("revoked code accepted")
		}
		return nil
	}))
	f.buyOnline(t)
	w := f.wallet(t, 11, 0, 0)
	withdraw := commissionCmd("withdraw")
	withdraw.Account, withdraw.Amount, withdraw.Revision, withdraw.Recipient = f.sponsor, 8, w.Sequence, "QA-only-999000"
	path := os.Getenv("HOPAXIS_COMMISSION_KEY_FILE")
	settlementCheck(t, os.Chmod(path, 0644))
	inventoryPost(t, f.bob, portalCommission, withdraw, 409)
	settlementCheck(t, os.Chmod(path, 0600))
	alt := withdraw
	alt.Key = identity.Random()
	inventoryRace(t, portalCommission, [2]webClient{f.bob, f.bob}, [2]any{withdraw, alt})
	f.wallet(t, 3, 0, 8)
	index, e := commissionIndexOf(f.db)
	settlementCheck(t, e)
	reject := commissionCmd("reject")
	reject.ID, reject.Account, reject.Amount, reject.Revision, reject.Reason = index.Requests[0], f.sponsor, 8, 1, "manual check failed"
	inventoryPost(t, f.admin, adminCommission, reject, 200)
	inventoryPost(t, f.admin, adminCommission, reject, 200)
	f.wallet(t, 11, 0, 0)
	f.commissionPolicy(t, "repeat", 1, 2)
	order := f.metadata(t, f.buyOnline(t)).Business.Order
	f.wallet(t, 11, 11, 0)
	reverse := commissionCmd("reverse")
	reverse.ID, reverse.Revision, reverse.Reason = order, 1, "manual reverse pending"
	inventoryPost(t, f.admin, adminCommission, reverse, 200)
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error { return matureCommissions(tx, time.Now().AddDate(0, 0, 2).Unix()) }))
	f.wallet(t, 11, 0, 0)
	var earned commissionEarned
	if err := persist.Load(f.db, commissionEarnKey(order), &earned); errors.Is(err, sql.ErrNoRows) || err != nil || earned.State != "reversed" {
		t.Fatal("reversed pending award released")
	}
}
