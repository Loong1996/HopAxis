package control

import (
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type settlementSite struct {
	*Server
	peers               map[string]*x509.Certificate
	user, sponsor, plan string
}

func settlementCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newSettlementSite(t *testing.T) *settlementSite {
	t.Helper()
	if os.Getenv("HOPAXIS_RUNTIME_TEST") == "" {
		t.Setenv("HOPAXIS_DB_DRIVER", "")
		t.Setenv("HOPAXIS_DB_DSN_FILE", "")
	}
	s, c := fixture(t)
	// Drive each reconciliation explicitly, even when run under -race.
	s.stop()
	s.workers.Wait()
	c.Nodes[0].Pool = "21000-21002"
	c.Destinations = []spec.Destination{{ID: "dest", Name: "Target", Target: "dest.test:443"}}
	c.Templates = []spec.Template{{ID: "tpl", Name: "Private", Driver: "native", Protocol: "tcp", Allow: []string{"10.1.0.1"}, Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}}}
	submit(t, s, c, 1)
	f := &settlementSite{Server: s, peers: map[string]*x509.Certificate{}}
	for _, id := range []string{"a", "ix"} {
		f.peers[id] = join(t, s, id)
		f.report(t, id, 0, "")
	}
	settlementCheck(t, s.db.Update(func(tx *sql.Tx) error {
		var err error
		f.sponsor, err = commerceCreate(tx, "sponsor@test.example", []byte("x"), "")
		if err != nil {
			return err
		}
		var invite string
		if err = tx.QueryRow("SELECT invite FROM commerce_accounts WHERE id=?", f.sponsor).Scan(&invite); err != nil {
			return err
		}
		f.user, err = commerceCreate(tx, "buyer@test.example", []byte("x"), invite)
		if err != nil {
			return err
		}
		if err = persist.Save(tx, "commerce-config", commerceSettings{AffiliateBPS: 1000, Withdrawal: true}); err != nil {
			return err
		}
		p, err := commerceOffer(tx, commercePlan{Name: "Monthly", Template: "tpl", Destination: "dest", Days: 30, Price: 1000, Public: true})
		if err != nil {
			return err
		}
		f.plan = p.(commercePlan).ID
		return commerceCredit(tx, f.user, "test", "initial", "CNY", commerceMaxCents-200)
	}))
	return f
}

func (f *settlementSite) report(t *testing.T, id string, generation int64, op string) *spec.Assignment {
	t.Helper()
	reply, err := f.exchange(f.peers[id], spec.Report{Applied: generation, Operation: op, Status: spec.NodeStatus{ID: id, Drivers: []string{"native", "limits-v1"}}})
	settlementCheck(t, err)
	return reply.Target
}

func (f *settlementSite) ack(t *testing.T, id string) *spec.Assignment {
	t.Helper()
	a, err := read[spec.Assignment](f.db, "SELECT body FROM assignments WHERE id=?", id)
	settlementCheck(t, err)
	return f.report(t, id, a.Generation, a.Operation)
}

func (f *settlementSite) buy() error {
	return f.db.Update(func(tx *sql.Tx) error {
		_, _, version, err := readSubscription(tx, f.user, f.plan)
		if err != nil {
			return err
		}
		_, err = commercePurchaseTx(tx, f.user, commercePurchase{Plan: f.plan, Key: identity.Random(), Version: version}, "purchase")
		return err
	})
}

func (f *settlementSite) adjust(t *testing.T, id string, amount int64) {
	t.Helper()
	body := fmt.Sprintf(`{"action":"adjust","account":%q,"text":"test","key":%q,"amount":%d}`, id, identity.Random(), amount)
	_, err := f.commerceAPI(httptest.NewRequest("POST", "/api/v2/commerce/action", strings.NewReader(body)), "admin")
	settlementCheck(t, err)
}

func (f *settlementSite) expect(t *testing.T, want int64, query string, args ...any) {
	t.Helper()
	var got int64
	settlementCheck(t, f.db.QueryRow(query, args...).Scan(&got))
	if got != want {
		t.Fatalf("%s got %d, want %d", query, got, want)
	}
}

func TestCommerceDeferredCommission(t *testing.T) {
	f := newSettlementSite(t)
	f.adjust(t, f.sponsor, commerceMaxCents)
	settlementCheck(t, f.buy())
	f.ack(t, "ix")
	f.ack(t, "a")
	for range 2 {
		settlementCheck(t, f.commerceReconcile())
	}
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders WHERE state='completed'")
	f.expect(t, 1, "SELECT count(*) FROM commerce_subscriptions WHERE account=?", f.user)
	f.expect(t, 1, "SELECT count(*) FROM events WHERE action='commission_deferred'")
	f.expect(t, 0, "SELECT count(*) FROM commerce_ledger WHERE kind='commission'")
	// A later rate change cannot alter the frozen entitlement. The real
	// admin action runs settlement before it debits the overfull account.
	settlementCheck(t, persist.Save(f.db, "commerce-config", commerceSettings{Withdrawal: true}))
	f.adjust(t, f.sponsor, -100)
	for range 2 {
		settlementCheck(t, f.commerceReconcile())
	}
	f.expect(t, commerceMaxCents, "SELECT cents FROM commerce_accounts WHERE id=?", f.sponsor)
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='commission' AND delta=100")
	f.expect(t, 0, "SELECT count(*) FROM kv WHERE k LIKE 'commerce-retry/%'")
	key := identity.Random()
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		return commerceWithdraw(tx, f.sponsor, key, 100)
	}))
	if err := f.db.Update(func(tx *sql.Tx) error {
		return commerceCredit(tx, f.sponsor, "test", "oversized", "CNY", 1)
	}); err == nil {
		t.Fatal("consumed withdrawal reservation")
	}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		return commerceSettleWithdrawal(tx, identity.Hash(f.sponsor+"/"+key), false)
	}))
	f.expect(t, commerceMaxCents, "SELECT cents FROM commerce_accounts WHERE id=?", f.sponsor)
}

func TestCommerceExpiryAndRefundReservation(t *testing.T) {
	f := newSettlementSite(t)
	settlementCheck(t, f.buy())
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		d, err := active(tx)
		if err != nil {
			return err
		}
		if d.Deadline.Sub(d.Job.CreatedAt) != 5*time.Minute {
			t.Fatal("missing purchase deadline")
		}
		d.Deadline = time.Now().Add(-time.Second)
		if err = persist.Save(tx, "deployment", d); err != nil {
			return err
		}
		if err = commerceCredit(tx, f.user, "test", "within", "CNY", 200); err != nil {
			return err
		}
		if commerceCredit(tx, f.user, "test", "over", "CNY", 1) == nil {
			t.Fatal("consumed refund reservation")
		}
		return nil
	}))
	if a := f.ack(t, "ix"); a == nil || len(a.Listeners) != 0 {
		t.Fatal("late acknowledgement did not roll back")
	}
	settlementCheck(t, f.commerceReconcile())
	f.expect(t, commerceMaxCents-1000, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	f.expect(t, 0, "SELECT count(*) FROM commerce_ledger WHERE kind='refund'")
	f.ack(t, "ix")
	for range 2 {
		settlementCheck(t, f.commerceReconcile())
	}
	f.expect(t, commerceMaxCents, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders WHERE state='failed'")
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='refund'")
	f.expect(t, 0, "SELECT count(*) FROM commerce_subscriptions")
}

func TestCommerceStuckRefundIsolation(t *testing.T) {
	f := newSettlementSite(t)
	settlementCheck(t, f.buy())
	d, err := active(f.db)
	settlementCheck(t, err)
	settlementCheck(t, f.cancel("admin", d.Job.ID))
	f.ack(t, "ix")
	// Simulate an existing overbooked balance and a later statement failure
	// after the balance update. Neither may lock out an administrator.
	_, err = f.db.Exec("UPDATE commerce_accounts SET cents=? WHERE id=?", commerceMaxCents, f.user)
	settlementCheck(t, err)
	f.adjust(t, f.sponsor, 7)
	f.expect(t, 7, "SELECT cents FROM commerce_accounts WHERE id=?", f.sponsor)
	f.adjust(t, f.user, -1000)
	_, err = f.db.Exec(`CREATE TRIGGER fail_refund BEFORE INSERT ON commerce_ledger WHEN NEW.kind='refund' BEGIN SELECT RAISE(ABORT,'test'); END`)
	settlementCheck(t, err)
	settlementCheck(t, f.commerceReconcile())
	f.expect(t, commerceMaxCents-1000, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	f.expect(t, 1, "SELECT count(*) FROM events WHERE action='order_deferred'")
	if f.buy() == nil {
		t.Fatal("duplicate purchase during unreconciled refund")
	}
	_, err = f.db.Exec("DROP TRIGGER fail_refund")
	settlementCheck(t, err)
	for range 2 {
		settlementCheck(t, f.commerceReconcile())
	}
	f.expect(t, commerceMaxCents, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='refund'")
}

func TestCommerceRepurchaseAfterStoppedServiceRemoval(t *testing.T) {
	f := newSettlementSite(t)
	settlementCheck(t, f.buy())
	f.ack(t, "ix")
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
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
	if !d.Deadline.IsZero() || len(d.Job.Nodes) != 2 {
		t.Fatalf("unexpected stop job: %+v", d.Job)
	}
	for _, node := range d.Job.Nodes {
		f.ack(t, node)
	}
	settlementCheck(t, f.commerceReconcile())
	cur, err := current(f.db)
	settlementCheck(t, err)
	previous := cur.Catalog.Services[0].ID
	cur.Catalog.Services = nil
	if job := submit(t, f.Server, cur.Catalog, cur.Revision); job.Status != "succeeded" {
		t.Fatal(job)
	}
	settlementCheck(t, f.buy())
	f.ack(t, "ix")
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	cur, err = current(f.db)
	settlementCheck(t, err)
	if len(cur.Catalog.Services) != 1 || cur.Catalog.Services[0].ID == previous {
		t.Fatal("repurchase did not create a new service")
	}
	f.expect(t, 1, "SELECT count(*) FROM commerce_subscriptions WHERE service=? AND expires>0", cur.Catalog.Services[0].ID)
}

func TestCommerceRenewalChecksUnchangedIX(t *testing.T) {
	f := newSettlementSite(t)
	settlementCheck(t, f.buy())
	f.ack(t, "ix")
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	n, err := status(f.db, "ix")
	settlementCheck(t, err)
	past := time.Now().Add(-time.Minute)
	n.LastSeen = &past
	data, err := json.Marshal(n)
	settlementCheck(t, err)
	_, err = f.db.Exec("UPDATE nodes SET status=? WHERE id=?", data, "ix")
	settlementCheck(t, err)
	if f.buy() == nil {
		t.Fatal("renewed through an offline IX")
	}
	f.report(t, "ix", 100000, "unexpected")
	if f.buy() == nil {
		t.Fatal("renewed through a diverged IX")
	}
	f.expect(t, 1, "SELECT count(*) FROM commerce_orders")
	f.expect(t, commerceMaxCents-1200, "SELECT cents FROM commerce_accounts WHERE id=?", f.user)
	f.ack(t, "ix")
	settlementCheck(t, f.buy())
	d, err := active(f.db)
	settlementCheck(t, err)
	if len(d.Job.Nodes) != 1 || d.Job.Nodes[0] != "a" {
		t.Fatalf("reassigned unchanged IX: %v", d.Job.Nodes)
	}
}

func TestCommerceSettlementBacklog(t *testing.T) {
	f := newSettlementSite(t)
	settlementCheck(t, f.buy())
	f.ack(t, "ix")
	f.ack(t, "a")
	// A full page of other orders with missing job records, all ordered
	// before the valid purchase. Simulate warnings from a previous run.
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		for i := range 32 {
			id := fmt.Sprintf("-orphan-%02d", i)
			if _, err := tx.Exec("INSERT INTO commerce_orders("+commerceOrderFields+",digest) VALUES(?,?,?,?,'gift',0,1,1,'pending',0,'d')", id, f.sponsor, f.plan, id); err != nil {
				return err
			}
			if err := persist.Save(tx, "commerce-retry/order/"+id, true); err != nil {
				return err
			}
		}
		return nil
	}))
	settlementCheck(t, f.commerceReconcile())
	f.expect(t, 0, "SELECT count(*) FROM commerce_subscriptions")
	settlementCheck(t, f.commerceReconcile())
	f.expect(t, 1, "SELECT count(*) FROM commerce_subscriptions WHERE account=?", f.user)
	f.expect(t, 100, "SELECT cents FROM commerce_accounts WHERE id=?", f.sponsor)
}
