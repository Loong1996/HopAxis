package control

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func newMeteredStockSite(t *testing.T) *inventorySite {
	t.Helper()
	f := newInventorySite(t)
	cur, err := current(f.db)
	settlementCheck(t, err)
	c := cur.Catalog
	c.Templates = []spec.Template{{ID: "metered-tpl", Name: "Private template", Driver: "native", Protocol: "tcp", Meter: true, Allow: []string{"10.1.0.1"}, Paths: []spec.Path{{Entry: "a"}}}}
	for _, id := range []string{"line-a", "line-b", "line-c"} {
		c.Services = append(c.Services, spec.Service{ID: id, TemplateID: "metered-tpl", Name: "Line", Target: "private.test:443", Disabled: true})
	}
	submit(t, f.Server, c, cur.Revision)
	return f
}

func (f *inventorySite) stock(t *testing.T, used, reserved, rules int, remaining int64) meteredCommand {
	t.Helper()
	raw, _ := f.admin.call(t, "GET /metered", "", 200)
	var state struct {
		Revision  int64
		Resources []meteredResource
	}
	settlementCheck(t, json.Unmarshal(raw, &state))
	if len(state.Resources) != 1 {
		t.Fatal(string(raw))
	}
	r := state.Resources[0]
	if r.Used != used || r.Reserved != reserved || r.Remaining != remaining || r.Rules != rules || r.Version == "" {
		t.Fatalf("inventory %+v want used=%d reserved=%d rules=%d remaining=%d", r, used, reserved, rules, remaining)
	}
	return meteredCommand{Template: r.Template, StockVersion: r.Version, Revision: state.Revision, Key: identity.Random()}
}

func (f *inventorySite) configure(t *testing.T) meteredCommand {
	t.Helper()
	cmd := f.stock(t, 0, 0, 0, -1)
	cmd.Action, cmd.Stock, cmd.RuleLimit = "inventory", new(1), new(2)
	inventoryPost(t, f.alice, "/metered", cmd, 401)
	for range 2 {
		inventoryPost(t, f.admin, "/metered", cmd, 200)
	}
	cmd.Stock = new(2)
	inventoryPost(t, f.admin, "/metered", cmd, 409)
	cmd.Key = identity.Random()
	inventoryPost(t, f.admin, "/metered", cmd, 409)
	return f.stock(t, 0, 0, 0, 1)
}

func grantStock(cmd meteredCommand, user, service string) meteredCommand {
	return meteredCommand{Action: "grant", Key: identity.Random(), Revision: cmd.Revision, StockVersion: cmd.StockVersion, Account: user, Service: service, Rate: meteredRate{Price: 100, Multiplier: 1000}}
}

func (f *inventorySite) openLine(t *testing.T, cmd meteredCommand) string {
	t.Helper()
	initial := inventoryPost(t, f.admin, "/metered", cmd, 200)
	finishMeteredChange(t, f.settlementSite)
	if !bytes.Equal(initial, inventoryPost(t, f.admin, "/metered", cmd, 200)) {
		t.Fatal("duplicate grant")
	}
	var result struct{ ID string }
	settlementCheck(t, json.Unmarshal(initial, &result))
	return result.ID
}

func (f *inventorySite) closeLine(t *testing.T, id string) {
	t.Helper()
	for range 2 {
		inventoryPost(t, f.admin, "/metered", meteredCommand{Action: "stop", ID: id}, 200)
	}
	inventoryPost(t, f.admin, "/metered", meteredCommand{Action: "reconcile"}, 200)
	finishMeteredChange(t, f.settlementSite)
}

func (f *inventorySite) deleteLine(t *testing.T, id string) {
	t.Helper()
	cur, err := current(f.db)
	settlementCheck(t, err)
	c := cur.Catalog
	for i, s := range c.Services {
		if s.ID == id {
			c.Services[i].Owner = ""
			inventoryPost(t, f.admin, "/plans", map[string]any{"revision": cur.Revision, "catalog": c}, 409)
			c.Services = slices.Delete(c.Services, i, i+1)
			break
		}
	}
	raw := inventoryPost(t, f.admin, "/plans", map[string]any{"revision": cur.Revision, "catalog": c}, 200)
	var preview spec.Preview
	settlementCheck(t, json.Unmarshal(raw, &preview))
	for range 2 {
		inventoryPost(t, f.admin, "/plans/"+preview.ID+"/apply", struct{}{}, 200)
	}
}

func TestMeteredInventoryAccountsAndDeletion(t *testing.T) {
	f := newMeteredStockSite(t)
	setup := f.configure(t)
	a := grantStock(setup, f.user, "line-a")
	stale := a
	stale.StockVersion = ""
	inventoryPost(t, f.admin, "/metered", stale, 409)
	first := f.openLine(t, a)
	conflict := a
	conflict.Account = f.sponsor
	inventoryPost(t, f.admin, "/metered", conflict, 409)
	b := f.stock(t, 1, 0, 1, 0)
	inventoryPost(t, f.admin, "/metered", grantStock(b, f.sponsor, "line-b"), 409)
	second := f.openLine(t, grantStock(b, f.user, "line-b"))
	c := f.stock(t, 1, 0, 2, 0)
	inventoryPost(t, f.admin, "/metered", grantStock(c, f.user, "line-c"), 409)
	c.Action, c.Stock, c.RuleLimit = "inventory", new(1), new(1)
	inventoryPost(t, f.admin, "/metered", c, 409)
	mine, _ := f.alice.call(t, "GET /portal/metered", "", 200)
	other, _ := f.bob.call(t, "GET /portal/metered?account="+f.user, "", 200)
	if !strings.Contains(string(mine), `"rules":2`) || strings.Contains(string(mine), "metered-tpl") || strings.Contains(string(mine), "private.test") || strings.Contains(string(mine), "stock_version") || strings.Contains(string(other), first) || strings.Contains(string(other), "inventory") {
		t.Fatalf("metered projection %s %s", mine, other)
	}
	f.closeLine(t, first)
	f.stock(t, 1, 0, 2, 0)
	f.deleteLine(t, "line-a")
	after := f.stock(t, 1, 0, 1, 0)
	inventoryPost(t, f.admin, "/metered", grantStock(after, f.sponsor, "line-c"), 409)
	f.closeLine(t, second)
	held := f.stock(t, 1, 0, 1, 0)
	inventoryPost(t, f.admin, "/metered", grantStock(held, f.sponsor, "line-c"), 409)
	f.deleteLine(t, "line-b")
	free := f.stock(t, 0, 0, 0, 1)
	f.openLine(t, grantStock(free, f.sponsor, "line-c"))
	inventoryPost(t, f.admin, "/metered", a, 200)
	f.stock(t, 1, 0, 1, 0)
	old, _ := f.alice.call(t, "GET /portal/metered", "", 200)
	if !strings.Contains(string(old), first) || !strings.Contains(string(old), second) || strings.Contains(string(old), "inventory") || strings.Contains(string(old), "endpoints") {
		t.Fatalf("deleted rules lost history or retained access %s", old)
	}
}

func TestMeteredInventoryTimeoutRaceAndRestock(t *testing.T) {
	f := newMeteredStockSite(t)
	setup := f.configure(t)
	cmds := [2]any{grantStock(setup, f.user, "line-a"), grantStock(setup, f.sponsor, "line-b")}
	idx := inventoryRace(t, "/metered", [2]webClient{f.admin, f.admin}, cmds)
	f.stock(t, 0, 1, 1, 0)
	f.expire(t, "a")
	f.stock(t, 0, 1, 1, 0)
	f.ack(t, "a")
	f.stock(t, 0, 1, 1, 0)
	// Even after the job finishes, the unprocessed grant holds its slot.
	inventoryPost(t, f.admin, "/metered", cmds[1-idx], 409)
	settlementCheck(t, f.meteredReconcile())
	inventoryPost(t, f.admin, "/metered", cmds[idx], 200)
	f.stock(t, 0, 0, 0, 1)
	f.openLine(t, cmds[1-idx].(meteredCommand))
	add := f.stock(t, 1, 0, 1, 0)
	add.Action, add.Amount = "restock", 1
	buy := cmds[idx].(meteredCommand)
	buy.Key, buy.Revision = identity.Random(), add.Revision
	inventoryPost(t, f.admin, "/metered", buy, 409)
	for range 2 {
		inventoryPost(t, f.admin, "/metered", add, 200)
	}
	add.Key = identity.Random()
	inventoryPost(t, f.admin, "/metered", add, 409)
	inventoryPost(t, f.admin, "/metered", buy, 409)
	updated := f.stock(t, 1, 0, 1, 1)
	buy.StockVersion = updated.StockVersion
	f.openLine(t, buy)
	f.stock(t, 2, 0, 2, 0)
}

func TestMeteredInventoryLegacyPause(t *testing.T) {
	t.Setenv("HOPAXIS_RUNTIME_TEST", "")
	f, g, _ := pausedMeteredSite(t)
	g.Template = ""
	g.StockVersion = ""
	settlementCheck(t, persist.Save(f.db, meteredKey, []*meteredGrant{g}))
	s := inventorySite{settlementSite: f, admin: testConsole(t, f.Server).login(t)}
	cmd := s.stock(t, 1, 0, 1, -1)
	cmd.Action, cmd.Stock, cmd.RuleLimit = "inventory", new(1), new(1)
	inventoryPost(t, s.admin, "/metered", cmd, 200)
	s.stock(t, 1, 0, 1, 0)
	f.adjust(t, f.sponsor, 100)
	settlementCheck(t, f.meteredReconcile())
	finishMeteredChange(t, f)
	s.stock(t, 1, 0, 1, 0)
}
