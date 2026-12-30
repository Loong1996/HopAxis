package control

import (
	"database/sql"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"strings"
	"testing"
	"time"
)

func TestCommerceRollback(t *testing.T) {
	f := newDirectSite(t, true)
	f.offer(t, "active", 2)
	warnings := func(match string) {
		t.Helper()
		settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
			out, e := commerceRollbackWarnings(tx)
			if e == nil && (match == "" && len(out) != 0 || !strings.Contains(strings.Join(out, "/"), match)) {
				t.Fatalf("wanted %q, received %v", match, out)
			}
			return e
		}))
	}
	warnings("直付")
	f.configure(t, false, paymentTariff{})
	warnings("")
	in := batchVoucher(f.inventorySite, 1)
	v := voucherIssue(t, f.inventorySite, in)
	warnings("兑换码")
	c := voucherGet(t, f.inventorySite, v.Codes[0])
	inventoryPost(t, f.admin, "/commerce/codes/revoke", map[string]any{"ids": []string{c.ID}, "confirm": true, "key": in.Key}, 200)
	warnings("")
	cfg, e := commerceConfig(f.db)
	settlementCheck(t, e)
	cfg.Registration = true
	settlementCheck(t, persist.Save(f.db, "commerce-config", cfg))
	access, e := accessPolicy(f.db)
	settlementCheck(t, e)
	access.RequireEmail = true
	settlementCheck(t, persist.Save(f.db, accessPolicyKey, access))
	warnings("注册")
	cfg.Registration = false
	settlementCheck(t, persist.Save(f.db, "commerce-config", cfg))
	f.configure(t, true, paymentTariff{Fee: true, Fixed: 10})
	id := f.order(t, f.alice, f.quote(t, f.alice, f.user, "0", ""))
	f.configure(t, false, paymentTariff{})
	warnings("恢复窗口")
	warnings("待付业务订单")
	f.expectPlan(t, 0, 1, 1)
	_, e = f.db.Exec("UPDATE pay_orders SET created=? WHERE id=?", time.Now().Add(-paymentRecoveryWindow).Unix(), id)
	settlementCheck(t, e)
	f.approve(t, id, "receipt-cutoff", 110)
	settlementCheck(t, f.p.deliverPaidBatch())
	warnings("人工复核")
}
