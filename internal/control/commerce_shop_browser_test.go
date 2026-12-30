package control

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func shopBrowser(t *testing.T, fixture func(*testing.T) *directSite, script string) *directSite {
	t.Helper()
	engine := os.Getenv("HOPAXIS_TEST_COMMERCE_UI")
	if engine != "webkit" && engine != "chromium" {
		t.Skip("HOPAXIS_TEST_COMMERCE_UI=webkit|chromium")
	}
	f := fixture(t)
	root, e := filepath.Abs("../../bin/next-release/commerce")
	settlementCheck(t, e)
	settlementCheck(t, os.MkdirAll(root, 0700))
	input, e := json.Marshal([]string{engine, strings.TrimSuffix(f.admin.base, "/api/v2"), f.admin.cookie.Value, f.alice.cookie.Value, f.plan, root})
	settlementCheck(t, e)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "python3", "-B", "../commerce/testdata/"+script)
	command.Stdin = bytes.NewReader(input)
	log, e := command.CombinedOutput()
	if e != nil {
		t.Fatalf("%v\n%s", e, string(log))
	}
	t.Log(string(log))
	return f
}
func browserSelfOffer(t *testing.T) *directSite {
	f := newDirectSite(t, true)
	f.offerSelf(t, 2, 1)
	return f
}
func TestCommerceVoucherBrowser(t *testing.T) {
	f := shopBrowser(t, browserSelfOffer, "voucher.py")
	f.expect(t, 1, "SELECT count(*) FROM commerce_subscriptions")
	f.expect(t, 500, "SELECT count(*) FROM commerce_codes")
}

func TestCommercePlanBrowser(t *testing.T) {
	f := shopBrowser(t, func(t *testing.T) *directSite {
		f := browserSelfOffer(t)
		inventoryPost(t, f.alice, "/portal/action", inventoryPurchase(f.user, f.plan, "0"), 200)
		f.finish(t)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			tick := time.NewTicker(200 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					done <- nil
					return
				case <-tick.C:
					if e := f.processPlanQueue(); e != nil {
						done <- e
						return
					}
				}
			}
		}()
		t.Cleanup(func() { cancel(); settlementCheck(t, <-done) })
		return f
	}, "shop_plans.py")
	id, _, _ := f.sub(t)
	_, rows := f.progress(t, "")
	if len(rows) != 1 || rows[0].Item.State != "completed" {
		t.Fatal("missing browser sync receipt")
	}
	s, e := selfLoad(f.db, f.user)
	settlementCheck(t, e)
	if s.Sources[id].Grant.Up != 7 {
		t.Fatal("browser sync did not reach the user")
	}
}

func TestCommerceRewardBrowser(t *testing.T) {
	f := shopBrowser(t, bonusSharedFixture, "shop_rewards.py")
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders WHERE kind='checkin'")
}

func TestCommerceTicketBrowser(t *testing.T) {
	f := shopBrowser(t, ticketMessagingSite, "shop_tickets.py")
	f.expect(t, 1, "SELECT count(*) FROM commerce_tickets")
}

func TestCommerceCommissionBrowser(t *testing.T) {
	f := shopBrowser(t, func(t *testing.T) *directSite {
		f := newCommissionSite(t)
		f.commissionPolicy(t, "repeat", 0, 5)
		f.buyOnline(t)
		inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "settings", Settings: commerceSettings{Registration: true}}, 200)
		f.alice = f.bob
		return f
	}, "shop_commissions.py")
	f.wallet(t, -10, 0, 0)
	f.expect(t, 204, "SELECT cents FROM commerce_accounts WHERE id=?", f.sponsor)
}

func TestCommerceStatementBrowser(t *testing.T) { shopBrowser(t, billingFixture, "shop_statements.py") }

func TestCommerceEnglishBrowser(t *testing.T) { shopBrowser(t, billingFixture, "shop_en.py") }

func TestCommercePolicyBrowser(t *testing.T) {
	f := shopBrowser(t, func(t *testing.T) *directSite {
		f := bonusSharedFixture(t)
		f.portalAuth.send = func(context.Context, string, string, string) error {
			t.Error("no external delivery expected")
			return context.Canceled
		}
		config, e := accessPolicy(f.db)
		settlementCheck(t, e)
		config.RequireEmail = true
		inventoryPost(t, f.admin, "/commerce/access", map[string]any{"policy": config}, 200)
		inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "settings", Settings: commerceSettings{Tickets: true}}, 200)
		inventoryPost(t, f.admin, "/commerce/renewals", renewalSettings{Plan: f.plan, renewalRule: weightedRule()}, 200)
		return f
	}, "shop_policy_en.py")
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders WHERE kind='checkin'")
}
