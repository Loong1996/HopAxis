package control

import (
	"database/sql"
	"encoding/json"
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type selfBatchReplyTest struct {
	Accepted       int
	Status, Ticket string
	Rows           []selfBatchResult
}

func selfBatchCall(t *testing.T, c webClient, cmd selfCommand, code int) selfBatchReplyTest {
	t.Helper()
	raw := inventoryPost(t, c, "/portal/selfservice", cmd, code)
	var out selfBatchReplyTest
	settlementCheck(t, json.Unmarshal(raw, &out))
	return out
}
func selfBatchItem(t *testing.T, line int, values map[string]any) selfBatchRow {
	t.Helper()
	raw, e := json.Marshal(values)
	settlementCheck(t, e)
	return selfBatchRow{Line: line, Rule: raw}
}
func selfBatchSite(t *testing.T) *inventorySite {
	t.Helper()
	f, _ := productSite(t)
	cur, _ := selfCurrent(t, f)
	g := testCustomerGrant()
	g.Limit = 10
	inventoryPost(t, f.admin, "/selfservice", selfCommand{Account: f.user, Action: "grant", Revision: cur.Revision, Grant: &g}, 200)
	return f
}
func selfCommandAt(t *testing.T, f *inventorySite, action string) selfCommand {
	t.Helper()
	curr, rec := selfCurrent(t, f)
	return selfCommand{Action: action, Account: f.user, Revision: curr.Revision, Version: rec.Version, Key: identity.Random()}
}
func TestSelfServiceBatchGroupsAndRetry(t *testing.T) {
	f := selfBatchSite(t)
	item := func(row, port int) selfBatchRow {
		body := map[string]any{"action": "create", "template": selfHandle(f.user, "t", "tpl"), "source": "manual", "name": "客户规则",
			"destination_mode": "custom", "target_host": "45.244.171.3", "target_port": 443}
		if port != 0 {
			body["port"] = port
		}
		return selfBatchItem(t, row, body)
	}
	cmd := selfCommandAt(t, f, "batch")
	cmd.Batch = &selfBatch{Version: 1, Fill: true, Rows: []selfBatchRow{item(1, 0), item(2, 21000), item(9, 21000),
		selfBatchItem(t, 10, map[string]any{"action": "create", "owner": "customer", "id": "x"}), item(23, 21001)}}
	cmd.Batch.Rows[0].Groups = []string{"订阅", "常用"}
	cmd.Preview = true
	preview := selfBatchCall(t, f.alice, cmd, 200)
	if preview.Accepted != 3 || preview.Rows[0].Port != 21002 || preview.Rows[2].State != "failed" || preview.Rows[3].State != "failed" {
		t.Fatal("wrong port priority or failure disposition", preview)
	}
	curr, rec := selfCurrent(t, f)
	if len(curr.Catalog.Services) != 0 || len(rec.Groups) > 0 {
		t.Fatal("preview changed state")
	}
	cmd.Preview = false
	cmd.Batch.Ticket = preview.Ticket
	cmd.Batch.Rows[0].Groups = []string{"changed"}
	selfBatchCall(t, f.alice, cmd, 409)
	cmd.Batch.Rows[0].Groups = []string{"订阅", "常用"}
	accepted := selfBatchCall(t, f.alice, cmd, 200)
	if accepted.Accepted != 3 || accepted.Status != "pending" {
		t.Fatal("batch not pending", accepted)
	}
	productAck(t, f)
	duplicate := selfBatchCall(t, f.alice, cmd, 200)
	if duplicate.Status != "succeeded" || duplicate.Rows[0].ID != accepted.Rows[0].ID {
		t.Fatal("retry started new service")
	}
	curr, rec = selfCurrent(t, f)
	if len(curr.Catalog.Services) != 3 || len(rec.Groups) != 2 {
		t.Fatal("lost ownership or group")
	}
	id := accepted.Rows[0].ID
	if !rec.Owned[id] || len(selfGroupNames(rec.Groups, id)) != 2 {
		t.Fatal("rule not grouped twice")
	}
	meta := selfCommandAt(t, f, "group")
	meta.Group = &selfGroupCommand{Op: "delete", ID: rec.Groups[0].ID}
	inventoryPost(t, f.bob, "/portal/selfservice", meta, 401)
	inventoryPost(t, f.alice, "/portal/selfservice", meta, 200)
	curr, rec = selfCurrent(t, f)
	if len(curr.Catalog.Services) != 3 || len(rec.Groups) != 1 || rec.Groups[0].Rules[0] != id {
		t.Fatal("deleting group removed rule or other group")
	}
	meta = selfCommandAt(t, f, "group")
	meta.Group = &selfGroupCommand{Op: "replace", Rules: []string{id}, Groups: []string{}}
	inventoryPost(t, f.alice, "/portal/selfservice", meta, 200)
	_, rec = selfCurrent(t, f)
	if len(rec.Groups[0].Rules) != 0 {
		t.Fatal("replace did not ungroup")
	}
	pause := selfCommandAt(t, f, "stop")
	pause.ID = id
	inventoryPost(t, f.alice, "/portal/selfservice", pause, 200)
	productAck(t, f)
	b := selfCommandAt(t, f, "batch")
	b.Preview = true
	b.Batch = &selfBatch{Version: 1, Rows: []selfBatchRow{selfBatchItem(t, 1, map[string]any{"action": "restart", "id": id})}}
	if plan := selfBatchCall(t, f.alice, b, 200); plan.Accepted != 0 || plan.Rows[0].State != "failed" {
		t.Fatal("restart would activate a paused rule")
	}
	b.Batch.Rows[0] = selfBatchItem(t, 1, map[string]any{"action": "start", "id": id})
	plan := selfBatchCall(t, f.alice, b, 200)
	if plan.Accepted != 1 {
		t.Fatal("start preview should be valid", plan)
	}
	inventoryPost(t, f.admin, "/selfservice", selfCommand{Action: "disable", Account: f.user, Version: b.Version, Revision: b.Revision}, 200)
	b.Preview = false
	b.Batch.Ticket = plan.Ticket
	selfBatchCall(t, f.alice, b, 409)
}

func TestSelfServiceManagedRuleIsolation(t *testing.T) {
	f := selfBatchSite(t)
	cmd := selfCommandAt(t, f, "create")
	cmd.Managed = &selfManaged{Up: 3, Down: 4}
	cmd.Template = "tpl"
	cmd.Name = "代建"
	cmd.DestinationMode = "custom"
	cmd.TargetHost = "45.244.171.3"
	cmd.TargetPort = 443
	cmd.Port = 21001
	inventoryPost(t, f.admin, "/selfservice", cmd, 200)
	productAck(t, f)
	cur, _ := selfCurrent(t, f)
	v := cur.Catalog.Services[0]
	if v.Self == nil || !v.Self.Managed || v.UpMbps != 3 || v.DownMbps != 4 {
		t.Fatal("managed controls lost")
	}
	for _, action := range []string{"start", "stop", "delete", "copy", "restart", "update"} {
		cmd = selfCommandAt(t, f, action)
		cmd.ID = v.ID
		inventoryPost(t, f.alice, "/portal/selfservice", cmd, 403)
		settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
			if _, e := f.selfExternal(tx, f.user, cmd, false); e == nil {
				t.Fatal("bot bypassed managed rule")
			}
			return nil
		}))
	}
	b := selfCommandAt(t, f, "batch")
	b.Preview = true
	b.Batch = &selfBatch{Version: 1, Rows: []selfBatchRow{selfBatchItem(t, 1, map[string]any{"action": "delete", "id": v.ID})}}
	if r := selfBatchCall(t, f.alice, b, 200); r.Accepted != 0 {
		t.Fatal("batch deleted read-only rule")
	}
	g := selfCommandAt(t, f, "group")
	g.Group = &selfGroupCommand{Op: "replace", Rules: []string{v.ID}}
	inventoryPost(t, f.alice, "/portal/selfservice", g, 403)
	current, _ := selfCurrent(t, f)
	if len(current.Catalog.Services) != 1 || current.Catalog.Services[0].Disabled {
		t.Fatal("read-only rule changed")
	}
	if slices.ContainsFunc(current.Plan.Listeners, func(l spec.Listener) bool { return l.NodeID == "a" && l.SelfTargets != nil }) {
		t.Fatal("private hop was subjected to customer target policy")
	}
	if !slices.ContainsFunc(current.Plan.Listeners, func(l spec.Listener) bool { return l.NodeID == "ix" && l.SelfTargets != nil }) {
		t.Fatal("final hop was unprotected")
	}
}
