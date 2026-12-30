package control

import (
	"database/sql"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"testing"
)

func TestManagedNATProduct(t *testing.T) {
	for _, driver := range []string{"nftables-managed", "iptables-managed"} {
		t.Run(driver, func(t *testing.T) {
			f := newInventorySite(t)
			cur, _ := selfCurrent(t, f)
			c := cur.Catalog
			c.Nodes[0].Bind = "10.1.0.1"
			c.Templates[0].Driver = driver
			c.Templates[0].Paths = []spec.Path{{Entry: "a"}}
			c.Templates[0].Meter = true
			submit(t, f.Server, c, cur.Revision)
			p := commercePlan{Name: "Netfilter", Self: &selfProduct{Grant: testCustomerGrant(), Reserve: 2}, Days: 2, Price: 50, Stock: 2, Public: true, Up: 20, Down: 10}
			p.Limits.QuotaBytes = 1 << 28
			settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
				item, e := commerceOffer(tx, p)
				if e == nil {
					f.plan = item.(commercePlan).ID
				}
				return e
			}))
			_, e := f.exchange(f.peers["a"], spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{driver, "native", "limits-v1", spec.SharedFeature, spec.SelfTargetFeature, spec.AccountLimitFeature, spec.AccountSessionFeature, "transport-v1", spec.RestartFeature}}})
			settlementCheck(t, e)
			sid, _ := productPurchase(t, f, f.user, f.alice)
			id := productCreate(t, f, sid, 0)
			live, _ := selfCurrent(t, f)
			if len(live.Plan.Listeners) != 1 {
				t.Fatal(live.Plan.Listeners)
			}
			l := live.Plan.Listeners[0]
			if l.Driver != driver || l.ServiceID != id || l.Port != 21000 || l.UpMbps != 20 || l.Limits == nil || l.Limits.ExpiresAt == "" || !l.Requires24() || len(l.Shared) != 1 || l.Shared[0].Policy.QuotaBytes != 1<<28 {
				t.Fatal(l)
			}
			if !methodMatch(c.Templates[0], "mode/managed-nat") || !methodMatch(c.Templates[0], "driver/"+spec.ListenerKernel(l)) {
				t.Fatal("global methods unavailable")
			}
		})
	}
}
