package control

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type selfChoiceResult struct {
	ID, Status, Source, Ticket string
	Port                       int
	Public                     []int `json:"public_ports"`
	Disabled                   bool
}

func selfChoice(t *testing.T, f *inventorySite, action, id, sid string) selfCommand {
	t.Helper()
	cmd := selfCommandAt(t, f, action)
	_, rec := selfCurrent(t, f)
	cmd.Source = rec.source(sid).handle(f.user)
	cmd.ID = id
	cmd.Template = selfHandle(f.user, "t", "tpl")
	cmd.Name = "业务入口"
	cmd.Protocol = "tcp"
	cmd.DestinationMode = "custom"
	cmd.TargetHost = "45.244.171.3"
	cmd.TargetPort = 443
	cmd.Auto = true
	return cmd
}

func chooseSelfPort(t *testing.T, client webClient, cmd selfCommand, code int) selfChoiceResult {
	t.Helper()
	var out selfChoiceResult
	raw := inventoryPost(t, client, "/portal/selfservice", cmd, code)
	settlementCheck(t, json.Unmarshal(raw, &out))
	if code == 200 && cmd.Preview && (out.Port == 0 || out.Ticket == "" || out.Status != "preview" || cmd.Source != out.Source) {
		t.Fatal("incomplete preview", out)
	}
	return out
}

func publishChoicePlan(t *testing.T, f *inventorySite, g selfGrant, reserve int) string {
	t.Helper()
	cur, _ := selfCurrent(t, f)
	p := commercePlan{Name: "公开自助权益", Days: 30, Price: 100, Public: true, Stock: 4, Self: &selfProduct{Grant: g, Reserve: reserve}}
	raw := inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "offer", Revision: &cur.Revision, Plan: p}, 200)
	settlementCheck(t, json.Unmarshal(raw, &p))
	f.plan = p.ID
	sid, _ := productPurchase(t, f, f.user, f.alice)
	return sid
}

func TestSelfSelectionPublicRandomOnly(t *testing.T) {
	f, _ := productSite(t)
	g := testCustomerGrant()
	g.Manual, g.Auto, g.Random, g.Limit = false, false, true, 0
	sid := publishChoicePlan(t, f, g, 0)
	cur, rec := selfCurrent(t, f)
	if rec.Grant.Enabled || len(rec.Sources) != 1 || len(cur.Plan.SelfHolds)+len(cur.Plan.Listeners) != 0 {
		t.Fatal("must issue entitlement only, without a manual grant")
	}
	source := selfSourceView(cur.Catalog, f.user, rec.source(sid), false, 0)
	if source["unlimited"] != true || source["remaining"].(int) < 1 {
		t.Fatal(source)
	}
	cmd := selfChoice(t, f, "create", "", sid)
	chooseSelfPort(t, f.alice, cmd, 403)
	cmd.Auto = false
	cmd.Port = 21000
	chooseSelfPort(t, f.alice, cmd, 403)
	cmd.Random = true
	cmd.Preview = true
	chooseSelfPort(t, f.alice, cmd, 403)
	cmd.Port = 0
	cmd.Auto = true
	chooseSelfPort(t, f.alice, cmd, 403)
	cmd.Auto = false
	cmd.Protocol = "udp"
	chooseSelfPort(t, f.alice, cmd, 403)
	cmd.Protocol = "tcp"
	cmd.Preview = false
	chooseSelfPort(t, f.alice, cmd, 409)
	cmd.Preview = true
	first := chooseSelfPort(t, f.alice, cmd, 200)
	cmd.Ticket = first.Ticket
	second := chooseSelfPort(t, f.alice, cmd, 200)
	if second.Port == first.Port || second.Ticket == first.Ticket || !slices.Equal(second.Public, []int{second.Port}) {
		t.Fatal("reroll did not change the selection", first, second)
	}
	cur, rec = selfCurrent(t, f)
	if len(cur.Catalog.Services) > 0 || rec.Version != cmd.Version {
		t.Fatal("preview altered services")
	}
	cmd.Preview = false
	chooseSelfPort(t, f.alice, cmd, 409)
	cmd.Ticket = second.Ticket
	otherSession := f.alice
	w := httptest.NewRecorder()
	settlementCheck(t, f.commerceSession(w, f.user))
	otherSession.cookie = w.Result().Cookies()[0]
	chooseSelfPort(t, otherSession, cmd, 409)
	bad := cmd
	bad.TargetPort = 8443
	chooseSelfPort(t, f.alice, bad, 409)
	out := chooseSelfPort(t, f.alice, cmd, 200)
	productAck(t, f)
	if out.ID == "" || chooseSelfPort(t, f.alice, cmd, 200).ID != out.ID {
		t.Fatal("retry allocated a new ID")
	}
	cur, _ = selfCurrent(t, f)
	if cur.Catalog.Services[0].Port != second.Port {
		t.Fatal("confirmed port changed")
	}
	edit := selfChoice(t, f, "update", out.ID, sid)
	edit.Auto = false
	edit.Port = second.Port
	edit.TargetPort = 8443
	chooseSelfPort(t, f.alice, edit, 200)
	productAck(t, f)
	edit = selfChoice(t, f, "update", out.ID, sid)
	edit.Auto = false
	edit.Random, edit.Preview = true, true
	next := chooseSelfPort(t, f.alice, edit, 200)
	if next.Port == second.Port {
		t.Fatal("change-number returned original port")
	}
	edit.Ticket, edit.Preview = next.Ticket, false
	chooseSelfPort(t, f.alice, edit, 200)
	productAck(t, f)
	cur, _ = selfCurrent(t, f)
	if v := cur.Catalog.Services[0]; v.ID != out.ID || v.Port != next.Port {
		t.Fatal("editing changed ID or lost selected port")
	}
	for range 2 {
		more := selfChoice(t, f, "create", "", sid)
		more.Auto, more.Random, more.Preview = false, true, true
		more.Ticket = chooseSelfPort(t, f.alice, more, 200).Ticket
		more.Preview = false
		chooseSelfPort(t, f.alice, more, 200)
		productAck(t, f)
	}
	full := selfChoice(t, f, "create", "", sid)
	full.Auto, full.Random, full.Preview = false, true, true
	chooseSelfPort(t, f.alice, full, 409)
}

func TestSelfSelectionConflictWithoutRevisionChange(t *testing.T) {
	f := selfBatchSite(t)
	cmd := selfChoice(t, f, "create", "", manualSelfSource)
	cmd.Preview = true
	p := chooseSelfPort(t, f.alice, cmd, 200)
	// A pending order takes a hold without deploying a catalog revision.
	book, e := loadSelfInventory(f.db)
	settlementCheck(t, e)
	book.Pending["order"] = selfLease{Account: f.sponsor, Service: "sg-b", Ports: &spec.SelfPortHold{
		Owner: "selfservice-" + f.sponsor, First: p.Port, Last: p.Port, Ports: map[string][]spec.EntryPort{"a": {{Port: p.Port, Endpoint: "10.1.0.1:21000"}}},
	}}
	settlementCheck(t, persist.Save(f.db, selfInventoryKey, book))
	cmd.Ticket, cmd.Preview = p.Ticket, false
	chooseSelfPort(t, f.alice, cmd, 409)
	cmd.Preview, cmd.Ticket = true, ""
	next := chooseSelfPort(t, f.alice, cmd, 200)
	if p.Port != 21000 || next.Port != 21001 {
		t.Fatal("stale port was not rechecked", p, next)
	}
	var review selfPortReview
	settlementCheck(t, persist.Load(f.db, cmd.reviewKey(false), &review))
	review.Expires = time.Now().Unix()
	settlementCheck(t, persist.Save(f.db, cmd.reviewKey(false), review))
	cmd.Preview, cmd.Ticket = false, next.Ticket
	chooseSelfPort(t, f.alice, cmd, 409)
}

func TestSelfSelectionRevokedMoveKeepsHistory(t *testing.T) {
	f, _ := productSiteWithQuota(t, 1<<24)
	g := testCustomerGrant()
	g.Limit = 0
	grant := selfCommandAt(t, f, "grant")
	grant.Grant = &g
	inventoryPost(t, f.admin, "/selfservice", grant, 200)
	oldID := productCreate(t, f, manualSelfSource, 21002)
	cur, _ := selfCurrent(t, f)
	oldListener := cur.Plan.Routes[0].ListenerIDs[0]
	group := selfCommandAt(t, f, "group")
	group.Group = &selfGroupCommand{Op: "create", Name: "客户组"}
	var created selfChoiceResult
	settlementCheck(t, json.Unmarshal(inventoryPost(t, f.alice, "/portal/selfservice", group, 200), &created))
	group = selfCommandAt(t, f, "group")
	group.Group = &selfGroupCommand{Op: "add", Rules: []string{oldID}, Groups: []string{created.ID}}
	inventoryPost(t, f.alice, "/portal/selfservice", group, 200)
	sid, _ := productPurchase(t, f, f.user, f.alice)
	inventoryPost(t, f.admin, "/selfservice", selfCommandAt(t, f, "revoke"), 200)
	productAck(t, f)
	move := selfChoice(t, f, "move", oldID, sid)
	chooseSelfPort(t, f.alice, move, 409)
	move.Preview = true
	bad := move
	bad.TargetHost = "127.0.0.1"
	chooseSelfPort(t, f.alice, bad, 422)
	bad = move
	bad.Source = manualSelfSource
	chooseSelfPort(t, f.alice, bad, 403)
	bad = move
	bad.Auto, bad.Port = false, 21002
	chooseSelfPort(t, f.alice, bad, 403)
	bad = move
	bad.Action = "copy"
	chooseSelfPort(t, f.alice, bad, 403)
	p := chooseSelfPort(t, f.alice, move, 200)
	if p.Disabled || p.Port != 21000 {
		t.Fatal("wrong move target", p)
	}
	move.Preview, move.Ticket = false, p.Ticket
	out := chooseSelfPort(t, f.alice, move, 200)
	productAck(t, f)
	cur, rec := selfCurrent(t, f)
	if len(cur.Catalog.Services) != 1 || out.ID == oldID || rec.History[oldID] != manualSelfSource || rec.History[out.ID] != sid {
		t.Fatal("ownership or ledger attribution changed")
	}
	v := cur.Catalog.Services[0]
	if v.ID != out.ID || v.Disabled || v.GrantQuota == nil || v.GrantQuota.QuotaBytes != 1<<24 || v.UpMbps != 20 || v.Port != 21000 || !rec.owns(f.user, v) {
		t.Fatal("new grant settings not applied", v)
	}
	rec.cleanGroups(cur.Catalog, f.user)
	if !slices.Equal(rec.Groups[0].Rules, []string{out.ID}) {
		t.Fatal("lost group", rec.Groups)
	}
	now := time.Now().UTC()
	b := spec.Batch{ID: identity.Random(), Usage: []spec.Usage{
		{Day: now.Format(time.DateOnly), NodeID: "a", ServiceID: oldID, ListenerID: oldListener, Role: "entry", RX: 87},
		{Day: now.Format(time.DateOnly), NodeID: "a", ServiceID: out.ID, ListenerID: cur.Plan.Routes[0].ListenerIDs[0], Role: "entry", RX: 23},
	}}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error { return saveBatch(tx, "a", b) }))
	read, e := readSelfUsage(f.db, rec, now)
	settlementCheck(t, e)
	if read.BySource[manualSelfSource].RX != 87 || read.BySource[sid].RX != 23 {
		t.Fatal("late usage migrated", read)
	}
}

func TestSelfSelectionCrossCopyQuotaAndRollback(t *testing.T) {
	f := selfBatchSite(t)
	oldID := productCreate(t, f, manualSelfSource, 21002)
	g := testCustomerGrant()
	g.Limit = 1
	g.TargetPorts = "443"
	sid := publishChoicePlan(t, f, g, 2)
	cmd := selfChoice(t, f, "copy", oldID, sid)
	chooseSelfPort(t, f.alice, cmd, 409)
	cmd.Preview = true
	bad := cmd
	bad.TargetPort = 8443
	chooseSelfPort(t, f.alice, bad, 422)
	bad = cmd
	bad.Action = "update"
	chooseSelfPort(t, f.alice, bad, 403)
	cmd.Ticket = chooseSelfPort(t, f.alice, cmd, 200).Ticket
	cmd.Preview = false
	copy := chooseSelfPort(t, f.alice, cmd, 200)
	productAck(t, f)
	stop := selfCommandAt(t, f, "stop")
	stop.ID = copy.ID
	inventoryPost(t, f.alice, "/portal/selfservice", stop, 200)
	productAck(t, f)
	move := selfChoice(t, f, "move", oldID, sid)
	move.Preview = true
	chooseSelfPort(t, f.alice, move, 409)
	del := selfCommandAt(t, f, "delete")
	del.ID = copy.ID
	inventoryPost(t, f.alice, "/portal/selfservice", del, 200)
	productAck(t, f)
	move = selfChoice(t, f, "move", oldID, sid)
	move.Preview = true
	move.Ticket = chooseSelfPort(t, f.alice, move, 200).Ticket
	move.Preview = false
	chooseSelfPort(t, f.alice, move, 200)
	rejectSelfAssignment(t, f)
	cur, rec := selfCurrent(t, f)
	if len(cur.Catalog.Services) != 1 || cur.Catalog.Services[0].ID != oldID || !rec.owns(f.user, cur.Catalog.Services[0]) || rec.History[oldID] != manualSelfSource {
		t.Fatal("failed move lost original rule")
	}
}

func TestSelfSelectionLargeReservation(t *testing.T) {
	f, _ := productSite(t)
	cur, _ := selfCurrent(t, f)
	cur.Catalog.Nodes[0].Pool = "1-65535"
	submit(t, f.Server, cur.Catalog, cur.Revision)
	g := testCustomerGrant()
	g.First, g.Last, g.Limit = 1, 65535, 0
	for _, count := range []int{0, 4097, 65535, 65536, -1} {
		_, err := selfProductBinding(cur.Catalog, commercePlan{Self: &selfProduct{Grant: g, Reserve: count}})
		if (err == nil) != (count >= 0 && count <= 65535) {
			t.Fatal("wrong reservation boundary", count, err)
		}
	}
	g.First, g.Last = 21000, 26000
	sid := publishChoicePlan(t, f, g, 4097)
	cur, rec := selfCurrent(t, f)
	src := rec.source(sid)
	if src.ReservedFirst != 21000 || src.ReservedLast != 25096 || len(cur.Plan.Listeners) != 0 {
		t.Fatal("incorrect reserved segment", src)
	}
	q := selfChoice(t, f, "create", "", sid)
	q.Auto, q.Port = false, 25097
	chooseSelfPort(t, f.alice, q, 403)
	q.Port = 25096
	chooseSelfPort(t, f.alice, q, 200)
	productAck(t, f)
}

func TestSelfSelectionMoveChecksDestinationBudgetAndKeepsPause(t *testing.T) {
	f, _ := productSiteWithQuota(t, 4096)
	g := testCustomerGrant()
	grant := selfCommandAt(t, f, "grant")
	grant.Grant = &g
	inventoryPost(t, f.admin, "/selfservice", grant, 200)
	oldID := productCreate(t, f, manualSelfSource, 21002)
	pause := selfCommandAt(t, f, "stop")
	pause.ID = oldID
	inventoryPost(t, f.alice, "/portal/selfservice", pause, 200)
	productAck(t, f)
	sid, _ := productPurchase(t, f, f.user, f.alice)
	cmd := selfChoice(t, f, "move", oldID, sid)
	cmd.Preview = true
	preview := chooseSelfPort(t, f.alice, cmd, 200)
	if !preview.Disabled {
		t.Fatal("move would clear a user pause")
	}
	_, rec := selfCurrent(t, f)
	owner := "selfservice-" + f.user
	quota := *selfGrantQuota(owner, rec.source(sid))
	key := sharedKey(planner.GrantQuotaID(owner, quota.PoolID, quota.Epoch))
	quota.PoolID = ""
	ledger := budgetLedger{Policy: quota, Members: map[string]budgetMember{"a": {Used: [2]uint64{4096, 0}, Held: [2]uint64{4096, 0}}}}
	settlementCheck(t, persist.Save(f.db, key, ledger))
	cmd.Preview, cmd.Ticket = false, preview.Ticket
	chooseSelfPort(t, f.alice, cmd, 409)
	cur, _ := selfCurrent(t, f)
	if cur.Catalog.Services[0].ID != oldID {
		t.Fatal("rejected move replaced rule")
	}
}

func TestSelfSelectionMeteredMoveRechecksDebt(t *testing.T) {
	f, p := selfMeteredFixture(t)
	initial := testCustomerGrant()
	grant := selfCommandAt(t, f, "grant")
	grant.Grant = &initial
	inventoryPost(t, f.admin, "/selfservice", grant, 200)
	inventoryPost(t, f.alice, "/portal/selfservice", selfClaimRequest(t, f, p, f.user), 200)
	_, rec := selfCurrent(t, f)
	var sid string
	for id := range rec.Sources {
		sid = id
	}
	id := productCreate(t, f, sid, 0)
	move := selfChoice(t, f, "move", id, manualSelfSource)
	move.Preview = true
	preview := chooseSelfPort(t, f.alice, move, 200)
	if preview.Port != 21002 {
		t.Fatal("former seat hold was ignored", preview)
	}
	book, err := selfBillingBook(f.db)
	settlementCheck(t, err)
	book.Seats[sid].Due = 1
	settlementCheck(t, persist.Save(f.db, selfMeterKey, book))
	move.Ticket, move.Preview = preview.Ticket, false
	chooseSelfPort(t, f.alice, move, 409)
	book.Seats[sid].Due = 0
	book.Seats[sid].Gap = true
	settlementCheck(t, persist.Save(f.db, selfMeterKey, book))
	chooseSelfPort(t, f.alice, move, 409)
	cur, _ := selfCurrent(t, f)
	if selfSourceID(cur.Catalog.Services[0]) != sid {
		t.Fatal("billing hold bypassed")
	}
}

func TestSelfSelectionManagedAndProtected(t *testing.T) {
	f := selfBatchSite(t)
	sid, _ := productPurchase(t, f, f.user, f.alice)
	cmd := managedExample(t, f, manualSelfSource, selfManaged{Up: 3})
	cmd.Port = 21002
	var created selfChoiceResult
	settlementCheck(t, json.Unmarshal(inventoryPost(t, f.admin, "/selfservice", cmd, 200), &created))
	productAck(t, f)
	for _, action := range []string{"move", "copy", "update", "stop", "delete", "restart"} {
		q := selfCommandAt(t, f, action)
		if action == "move" || action == "copy" || action == "update" {
			q = selfChoice(t, f, action, created.ID, sid)
		}
		q.ID, q.Preview = created.ID, true
		chooseSelfPort(t, f.alice, q, 403)
	}
	for _, reason := range []string{"admin", "balance", "target_policy", "unknown"} {
		if selfCanMove(spec.Service{Disabled: true, Self: &spec.SelfRule{Stops: []string{reason}}}) {
			t.Fatal("can clear", reason)
		}
	}
}
