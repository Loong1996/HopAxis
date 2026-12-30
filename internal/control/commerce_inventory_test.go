package control

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type inventorySite struct {
	*settlementSite
	admin, alice, bob webClient
}

func newInventorySite(t *testing.T) *inventorySite {
	t.Helper()
	if !integrationDBFixture(t) {
		t.Setenv("HOPAXIS_RUNTIME_TEST", "")
	}
	return inventoryFromSite(t, newSettlementSite(t))
}
func inventoryFromSite(t *testing.T, f *settlementSite) *inventorySite {
	t.Helper()
	f.adjust(t, f.sponsor, 200)
	client := testConsole(t, f.Server)
	user := func(id string) webClient {
		out := httptest.NewRecorder()
		settlementCheck(t, f.commerceSession(out, id))
		c := client
		c.cookie = out.Result().Cookies()[0]
		return c
	}
	return &inventorySite{f, client.login(t), user(f.user), user(f.sponsor)}
}

func inventoryPost(t *testing.T, c webClient, path string, cmd any, want int) []byte {
	t.Helper()
	b, err := json.Marshal(cmd)
	settlementCheck(t, err)
	body, _ := c.call(t, "POST "+path, string(b), want)
	return body
}

// Start the two requests together through the TLS mux, with independent
// cookies and request bodies. Neither caller can rely on UI availability.
func inventoryRace(t *testing.T, path string, clients [2]webClient, commands [2]any) int {
	t.Helper()
	start := make(chan struct{})
	done := make(chan int, 2)
	var status [2]int
	for i, c := range clients {
		body, err := json.Marshal(commands[i])
		settlementCheck(t, err)
		req, err := http.NewRequest("POST", c.base+path, bytes.NewReader(body))
		settlementCheck(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(c.cookie)
		go func() {
			<-start
			resp, err := c.http.Do(req)
			if err == nil {
				status[i] = resp.StatusCode
				resp.Body.Close()
			}
			done <- i
		}()
	}
	close(start)
	<-done
	<-done
	for i := range clients {
		if status[i] == 200 && status[1-i] == 409 {
			return i
		}
	}
	t.Fatalf("expected one success and one inventory conflict, got %v", status)
	return -1
}

func (f *inventorySite) expire(t *testing.T, node string) {
	t.Helper()
	d, err := active(f.db)
	settlementCheck(t, err)
	if d.Deadline.Sub(d.Job.CreatedAt) != 5*time.Minute {
		t.Fatalf("unexpected opening deadline %v", d.Deadline)
	}
	d.Deadline = time.Now().Add(-time.Second)
	settlementCheck(t, persist.Save(f.db, "deployment", d))
	if rollback := f.ack(t, node); rollback == nil || len(rollback.Listeners) != 0 {
		t.Fatal("expired ACK did not trigger rollback")
	}
}

func (f *inventorySite) offer(t *testing.T, mode string, stock int) {
	t.Helper()
	cur, err := current(f.db)
	settlementCheck(t, err)
	p := commercePlan{Name: "Limited", Template: "tpl", Destination: "dest", Price: 100, Days: 1, Public: true, StockMode: mode, Stock: stock, MaxQuantity: 3, Limits: spec.ServiceLimits{QuotaBytes: 1000}}
	body := inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "offer", Revision: &cur.Revision, Plan: p}, 200)
	settlementCheck(t, json.Unmarshal(body, &p))
	f.plan = p.ID
}

func (f *inventorySite) expectPlan(t *testing.T, used, reserved, remaining int) {
	t.Helper()
	body, _ := f.admin.call(t, "GET /commerce/state", "", 200)
	var state struct {
		Plans []struct {
			ID        string
			Inventory struct{ Used, Reserved, Remaining int }
		}
	}
	settlementCheck(t, json.Unmarshal(body, &state))
	for _, p := range state.Plans {
		if p.ID == f.plan {
			v := p.Inventory
			if v.Used != used || v.Reserved != reserved || v.Remaining != remaining {
				t.Fatalf("inventory %+v want used=%d reserved=%d remaining=%d", v, used, reserved, remaining)
			}
			return
		}
	}
	t.Fatal("missing plan")
}

func inventoryPurchase(user, plan, version string) commerceCommand {
	return commerceCommand{Action: "purchase", Account: user, ID: plan, SubscriptionVersion: version, Key: identity.Random()}
}

func TestCommerceInventorySoldLoopback(t *testing.T) {
	f := newInventorySite(t)
	f.offer(t, "sold", 2)
	buy := inventoryPurchase(f.user, f.plan, "0")
	buy.commerceSelection = commerceSelection{PeriodDays: new(1), UnitPrice: new(int64(100)), Quantity: new(3)}
	inventoryPost(t, f.alice, "/portal/action", buy, 409)
	buy.Quantity = new(2)
	inventoryPost(t, f.bob, "/portal/action", buy, 401)
	initial := inventoryPost(t, f.alice, "/portal/action", buy, 200)
	if !bytes.Equal(initial, inventoryPost(t, f.alice, "/portal/action", buy, 200)) {
		t.Fatal("replay lost pending order")
	}
	f.expectPlan(t, 0, 2, 0)
	f.expire(t, "ix")
	f.expectPlan(t, 0, 2, 0)
	f.ack(t, "ix")
	f.expectPlan(t, 0, 0, 2)
	if !strings.Contains(string(inventoryPost(t, f.alice, "/portal/action", buy, 200)), `"state":"failed"`) {
		t.Fatal("failed order was resubmitted")
	}
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='refund'")
	f.expect(t, commerceMaxCents-200, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	buy.Key = identity.Random()
	inventoryPost(t, f.alice, "/portal/action", buy, 200)
	f.ack(t, "ix")
	f.ack(t, "a")
	f.expectPlan(t, 2, 0, 0)
	f.expectPlan(t, 2, 0, 0)
	other := inventoryPurchase(f.sponsor, f.plan, "0")
	inventoryPost(t, f.bob, "/portal/action", other, 409)
	body, _ := f.bob.call(t, "GET /portal/state", "", 200)
	if strings.Contains(string(body), f.user) || strings.Contains(string(body), `"reserved":`) || !strings.Contains(string(body), `"remaining":0`) {
		t.Fatalf("portal projection exposed accounting data or missed stock %s", body)
	}
	var version string
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		_, _, v, e := readSubscription(tx, f.user, f.plan)
		version = v
		return e
	}))
	inventoryPost(t, f.alice, "/portal/action", inventoryPurchase(f.user, f.plan, version), 409)
	stop := commerceCommand{Action: "stop", ID: f.plan, Account: f.user, Key: identity.Random(), SubscriptionVersion: version}
	inventoryPost(t, f.admin, "/commerce/action", stop, 200)
	f.ack(t, "a")
	f.ack(t, "ix")
	f.expectPlan(t, 2, 0, 0)

	add := commerceCommand{Action: "restock", ID: f.plan, Key: identity.Random(), Amount: 1, ExpectedStock: new(2)}
	inventoryPost(t, f.alice, "/portal/action", add, 403)
	for range 2 {
		inventoryPost(t, f.admin, "/commerce/action", add, 200)
	}
	f.expectPlan(t, 2, 0, 1)
	add.Amount = 2
	inventoryPost(t, f.admin, "/commerce/action", add, 409)
	add.Key = identity.Random()
	inventoryPost(t, f.admin, "/commerce/action", add, 409)
	add.ExpectedStock = nil
	inventoryPost(t, f.admin, "/commerce/action", add, 422)
	gift := commerceCommand{Action: "gift", Account: f.sponsor, ID: f.plan, Key: identity.Random(), SubscriptionVersion: "0"}
	inventoryPost(t, f.admin, "/commerce/action", gift, 200)
	f.ack(t, "ix")
	f.ack(t, "a")
	f.expectPlan(t, 3, 0, 0)
	// The gift is free. Only the earlier 10% commission changed this wallet.
	f.expect(t, 220, "SELECT cents FROM commerce_accounts WHERE id=?", f.sponsor)
}

func TestCommerceInventoryLastUnit(t *testing.T) {
	for _, mode := range []string{"", "sold"} {
		t.Run("mode-"+mode, func(t *testing.T) {
			f := newInventorySite(t)
			f.offer(t, mode, 1)
			clients := [2]webClient{f.alice, f.bob}
			users := [2]string{f.user, f.sponsor}
			cmds := [2]any{inventoryPurchase(users[0], f.plan, "0"), inventoryPurchase(users[1], f.plan, "0")}
			winner := inventoryRace(t, "/portal/action", clients, cmds)
			f.expectPlan(t, 0, 1, 0)
			f.ack(t, "ix")
			f.ack(t, "a")
			// Simulate delayed settlement. The deployment slot is already
			// free but the pending order must still block the other account.
			other := users[1-winner]
			err := f.db.Update(func(tx *sql.Tx) error {
				_, e := commercePurchaseTx(tx, other, commercePurchase{Plan: f.plan, Key: identity.Random(), Version: "0"}, "purchase")
				return e
			})
			if err == nil || !strings.Contains(err.Error(), "库存") {
				t.Fatalf("second purchase while unsettled: %v", err)
			}
			f.expectPlan(t, 1, 0, 0)
			f.expect(t, 1, "SELECT count(*) FROM commerce_orders")
			inventoryPost(t, clients[1-winner], "/portal/action", cmds[1-winner], 409)
			if mode == "" {
				settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
					_, expiry, v, e := readSubscription(tx, users[winner], f.plan)
					if e != nil {
						return e
					}
					before, e := countSeats(tx, expiry)
					if e != nil || before[f.plan].Used != 0 {
						t.Fatalf("expired seat retained: %v %v", before, e)
					}
					_, e = commercePurchaseTx(tx, users[winner], commercePurchase{Plan: f.plan, Key: identity.Random(), Version: v}, "purchase")
					if e != nil {
						return e
					}
					atExpiry, e := countSeats(tx, expiry)
					if e != nil || atExpiry[f.plan] != (seatCount{Reserved: 1}) {
						t.Fatalf("lost renewal at expiry: %v %v", atExpiry, e)
					}
					return nil
				}))
				f.expectPlan(t, 1, 0, 0)
				f.ack(t, "a")
				f.expectPlan(t, 1, 0, 0)
			}
		})
	}
}

func TestCommerceInventoryRollbackSavepoint(t *testing.T) {
	f := newInventorySite(t)
	f.offer(t, "sold", 1)
	f.adjust(t, f.sponsor, -199)
	inventoryPost(t, f.bob, "/portal/action", inventoryPurchase(f.sponsor, f.plan, "0"), 409)
	f.expectPlan(t, 0, 0, 1)
	settlementCheck(t, f.buy())
	f.ack(t, "ix")
	f.ack(t, "a")
	// A failure after the sold count was updated must restore the hold.
	_, err := f.db.Exec(`CREATE TRIGGER reject_settlement BEFORE UPDATE ON commerce_orders BEGIN SELECT RAISE(ABORT,'defer'); END`)
	settlementCheck(t, err)
	f.expectPlan(t, 0, 1, 0)
	f.expect(t, 0, "SELECT count(*) FROM commerce_subscriptions")
	_, err = f.db.Exec("DROP TRIGGER reject_settlement")
	settlementCheck(t, err)
	f.expectPlan(t, 1, 0, 0)
	f.expect(t, 1, "SELECT count(*) FROM commerce_subscriptions")
}

func TestCommerceInventoryAutoRenewAndPack(t *testing.T) {
	f := newInventorySite(t)
	f.offer(t, "sold", 1)
	settlementCheck(t, f.buy())
	f.ack(t, "ix")
	f.ack(t, "a")
	f.expectPlan(t, 1, 0, 0)
	inventoryPost(t, f.admin, "/commerce/renewals", renewalSettings{Plan: f.plan, renewalRule: renewalRule{Auto: true, PackBytes: 250, PackPrice: 10}}, 200)
	book, err := loadRenewalBook(f.db)
	settlementCheck(t, err)
	var expiry int64
	settlementCheck(t, f.db.QueryRow("SELECT expires FROM commerce_subscriptions WHERE account=?", f.user).Scan(&expiry))
	cmd := renewalCommand{Action: "enable", Account: f.user, Plan: f.plan, renewalQuote: renewalQuote{Expires: expiry, Version: book.Plans[f.plan].Version}}
	renewalPost(t, f.alice, cmd, 200)
	cmd.Action, cmd.Key = "pack", identity.Random()
	renewalPost(t, f.alice, cmd, 200)
	f.ack(t, "a")
	f.expectPlan(t, 1, 0, 0)
	due := func() time.Time { return time.Unix(expiry-3600, 0) }
	settlementCheck(t, f.commerceRenewDue(t.Context(), due))
	f.expect(t, 0, "SELECT count(*) FROM commerce_orders WHERE kind='renew'")
	inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "restock", ID: f.plan, Key: identity.Random(), ExpectedStock: new(1), Amount: 1}, 200)
	settlementCheck(t, f.commerceRenewDue(t.Context(), due))
	f.expectPlan(t, 1, 1, 0)
	f.ack(t, "a")
	f.expectPlan(t, 2, 0, 0)
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders WHERE kind='renew'")
}
