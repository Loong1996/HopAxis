package control

import (
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestSelfQuotaDisplayWeightedRemainder(t *testing.T) {
	db := subscriptionGuardDB(t)
	now := time.Now().UTC()
	q := spec.SharedQuota{QuotaBytes: 1000, MultiplierMilli: 1500, Direction: "download"}
	for _, v := range []struct {
		used      uint64
		exhausted bool
	}{{600, false}, {666, true}} {
		p := budgetLedger{Policy: q, Members: map[string]budgetMember{"a": {Used: [2]uint64{v.used, 0}, Held: [2]uint64{666, 0}}}}
		settlementCheck(t, persist.Save(db, sharedKey("display"), p))
		shown, e := selfQuotaSummary(db, "display", q, now)
		settlementCheck(t, e)
		if shown.Consumed != v.used*3/2 || shown.Remaining != 1000-shown.Consumed || shown.Exhausted != v.exhausted {
			t.Fatal("weighted quota must reflect raw spend authority, not the nominal remaining fraction", shown)
		}
	}
}

func TestSelfAccountQuotaPauseOnlyCurrentCycleAndVersion(t *testing.T) {
	db := subscriptionGuardDB(t)
	r := accountLimitRule{Account: "buyer", Version: 8, Enabled: true, Direction: "total", MultiplierMilli: 1000, Cycle: "monthly", ResetDay: 1, QuotaBytes: 4096}
	settlementCheck(t, persist.Save(db, accountLimitKey, map[string]accountLimitRule{r.Account: r}))
	start, _ := (dispatchRule{Cycle: r.Cycle, ResetDay: r.ResetDay}).window(time.Now().UTC())
	for _, item := range []struct {
		version uint64
		paused  string
		want    bool
	}{{8, start, true}, {7, start, false}, {8, "2001-01-01", false}, {8, "", false}} {
		settlementCheck(t, persist.Save(db, accountLimitKey+"/"+r.Account, accountPoolState{Version: item.version, PausedSince: item.paused}))
		value, e := selfAccountQuotaPaused(db, r.Account)
		settlementCheck(t, e)
		if value != item.want {
			t.Fatal("stale account pause in the portal", item)
		}
	}
}

func applySelfReset(t *testing.T, f *inventorySite, request selfReset) {
	t.Helper()
	cmd := selfCommandAt(t, f, "reset")
	cmd.Reset = &request
	cmd.Preview = true
	inventoryPost(t, f.alice, "/portal/selfservice", cmd, 403)
	raw := inventoryPost(t, f.admin, "/selfservice", cmd, 200)
	var view struct{ Ticket string }
	settlementCheck(t, json.Unmarshal(raw, &view))
	if view.Ticket == "" {
		t.Fatal("missing approval ticket")
	}
	cmd.Preview = false
	inventoryPost(t, f.admin, "/selfservice", cmd, 409)
	cmd.Reset.Ticket = view.Ticket
	inventoryPost(t, f.admin, "/selfservice", cmd, 200)
	productAck(t, f)
	inventoryPost(t, f.admin, "/selfservice", cmd, 200)
}

func TestSelfServiceDisplayResetAndLateUsage(t *testing.T) {
	f := selfBatchSite(t)
	id := productCreate(t, f, manualSelfSource, 21000)
	cur, _ := selfCurrent(t, f)
	listener := cur.Plan.Routes[0].ListenerIDs[0]
	now := time.Now().UTC()
	sample := func(day time.Time, rx uint64) {
		b := spec.Batch{ID: identity.Random(), Usage: []spec.Usage{{Day: day.Format(time.DateOnly), NodeID: "a", ServiceID: id, ListenerID: listener, Role: "entry", RX: rx}}}
		settlementCheck(t, f.db.Update(func(tx *sql.Tx) error { return saveBatch(tx, "a", b) }))
	}
	sample(now.AddDate(0, 0, -1), 20)
	sample(now, 90)
	applySelfReset(t, f, selfReset{Scope: "display", Reason: "客户核对后重新统计"})
	sample(now.AddDate(0, 0, -1), 10)
	sample(now, 30)
	_, rec := selfCurrent(t, f)
	index, e := readSelfUsage(f.db, rec, now)
	settlementCheck(t, e)
	if index.Raw[id].RX != 150 || index.BySource[manualSelfSource].RX != 150 || index.Visible[id].RX != 30 {
		t.Fatalf("wrong reset treatment %+v", index)
	}
}

func TestSelfServiceRollbackAndExpiry(t *testing.T) {
	f, _ := productSite(t)
	warnings, e := selfRollbackWarnings(f.db)
	settlementCheck(t, e)
	if len(warnings) > 0 {
		t.Fatal("unrelated old grant blocked rollback", warnings)
	}
	cur, rec := selfCurrent(t, f)
	g := testCustomerGrant()
	g.ExpiresAt = time.Now().UTC().Add(2 * time.Second).Format(time.RFC3339Nano)
	cmd := selfCommand{Account: f.user, Revision: cur.Revision, Version: rec.Version, Action: "grant", Grant: &g}
	inventoryPost(t, f.admin, "/selfservice", cmd, 200)
	id := productCreate(t, f, manualSelfSource, 21001)
	cur, rec = selfCurrent(t, f)
	if !rec.Owned[id] || cur.Catalog.Services[0].Limits.ExpiresAt == "" {
		t.Fatal("missing local deadline")
	}
	warnings, e = selfRollbackWarnings(f.db)
	settlementCheck(t, e)
	if len(warnings) < 2 || strings.Contains(strings.Join(warnings, ""), f.user) {
		t.Fatal("rollback guard missing or unsafe", warnings)
	}
	for _, l := range cur.Plan.Listeners {
		if l.Role == "entry" && (l.Limits == nil || l.Limits.ExpiresAt != g.ExpiresAt) {
			t.Fatal("local entry has no expiry")
		}
	}
	until, err := time.Parse(time.RFC3339, g.ExpiresAt)
	settlementCheck(t, err)
	time.Sleep(time.Until(until) + time.Millisecond)
	settlementCheck(t, f.selfExpireDue(time.Now()))
	productAck(t, f)
	cur, rec = selfCurrent(t, f)
	if len(cur.Plan.Listeners) > 0 || !cur.Catalog.Services[0].Disabled || !slices.Contains(cur.Catalog.Services[0].Self.Stops, "expired") {
		t.Fatal("expired rule failed to retire")
	}
	check := selfCommandAt(t, f, "start")
	check.ID = id
	inventoryPost(t, f.alice, "/portal/selfservice", check, 403)
	cleanup := selfCommandAt(t, f, "delete")
	cleanup.ID = id
	inventoryPost(t, f.alice, "/portal/selfservice", cleanup, 200)
	disable := selfCommandAt(t, f, "disable")
	inventoryPost(t, f.admin, "/selfservice", disable, 200)
	warnings, e = selfRollbackWarnings(f.db)
	settlementCheck(t, e)
	if len(warnings) > 0 {
		t.Fatal("controlled rollback remained blocked", warnings)
	}
}

func TestSelfServiceSharedQuotaReset(t *testing.T) {
	f, _ := productSite(t)
	cur, _ := selfCurrent(t, f)
	cur.Catalog.Templates[0].Meter = true
	submit(t, f.Server, cur.Catalog, cur.Revision)
	g := testCustomerGrant()
	g.Limits = &spec.ServiceLimits{QuotaBytes: 100 << 20, Direction: "total", MultiplierMilli: 1000}
	cmd := selfCommandAt(t, f, "grant")
	cmd.Grant = &g
	inventoryPost(t, f.admin, "/selfservice", cmd, 200)
	productCreate(t, f, manualSelfSource, 21000)
	second := selfCommandAt(t, f, "create")
	second.Name = "限额代建"
	second.Template = "tpl"
	second.Port = 21001
	second.TargetHost = "45.244.171.3"
	second.TargetPort = 443
	second.DestinationMode = "custom"
	second.Managed = &selfManaged{Limits: &spec.ServiceLimits{QuotaBytes: 50 << 20}}
	inventoryPost(t, f.admin, "/selfservice", second, 200)
	productAck(t, f)
	a, _ := selfCurrent(t, f)
	id := a.Catalog.Services[1].ID
	if a.Catalog.Services[0].GrantQuota.PoolID != a.Catalog.Services[1].GrantQuota.PoolID {
		t.Fatal("not a single pool")
	}
	applySelfReset(t, f, selfReset{Scope: "grant", Source: "manual", Reason: "新核算周期"})
	b, rec := selfCurrent(t, f)
	if rec.ManualEpoch == "" || rec.ManualEpoch != b.Catalog.Services[0].GrantQuota.Epoch || rec.ManualEpoch != b.Catalog.Services[1].GrantQuota.Epoch || b.Catalog.Services[1].SharedQuota.Epoch != "" {
		t.Fatal("grant epoch did not apply atomically")
	}
	applySelfReset(t, f, selfReset{Scope: "rule", Rule: id, Reason: "单独额度"})
	c, _ := selfCurrent(t, f)
	if c.Catalog.Services[1].SharedQuota.Epoch == "" || c.Catalog.Services[1].GrantQuota.Epoch != rec.ManualEpoch || !c.Catalog.Services[1].Self.Managed {
		t.Fatal("rule reset changed grant or ownership")
	}
}
