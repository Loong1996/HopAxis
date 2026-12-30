package control

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func finishMeteredChange(t *testing.T, f *settlementSite) {
	t.Helper()
	d, err := active(f.db)
	settlementCheck(t, err)
	if d.Job.Status != "pending" {
		t.Fatal("no deployment pending")
	}
	for _, id := range d.Job.Nodes {
		f.ack(t, id)
	}
	settlementCheck(t, f.meteredReconcile())
}

// Port 21000 belongs to an ordinary service. The metered service consequently
// receives 21001 on both nodes, with two different public NAT mappings.
func pausedMeteredSite(t *testing.T) (*settlementSite, *meteredGrant, int64) {
	t.Helper()
	f := newSettlementSite(t)
	cur, err := current(f.db)
	settlementCheck(t, err)
	c := cur.Catalog
	c.Nodes[0].NAT = []spec.PortMap{{Port: 21001, External: 43001}}
	c.Nodes[1].Pool = "21000-21002"
	c.Nodes[1].NAT = []spec.PortMap{{Port: 21001, External: 45001}}
	c.Templates = []spec.Template{
		{ID: "dual", Meter: true, Protocol: "both", Driver: "native", Allow: []string{"10.1.0.1"}, Paths: []spec.Path{{Entry: "a"}, {Entry: "ix"}}},
		{ID: "single", Protocol: "tcp", Driver: "native", Allow: []string{"10.1.0.1"}, Paths: []spec.Path{{Entry: "a"}}},
	}
	c.Services = []spec.Service{
		{ID: "ordinary", TemplateID: "single", Port: 21000, Target: "other.test:443"},
		{ID: "first", TemplateID: "dual", Target: "private.test:443", Disabled: true},
	}
	j := submit(t, f.Server, c, cur.Revision)
	f.ack(t, "a")
	f.adjust(t, f.sponsor, 100)
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		_, err := meteredChange(tx, meteredCommand{Action: "grant", Key: identity.Random(), Account: f.sponsor, Service: "first", Revision: j.Revision, Rate: meteredRate{Price: 100, Multiplier: 1000}})
		return err
	}))
	finishMeteredChange(t, f)
	cur, err = current(f.db)
	settlementCheck(t, err)
	opened := cur.Revision
	f.adjust(t, f.sponsor, -100)
	settlementCheck(t, f.meteredReconcile())
	finishMeteredChange(t, f)
	g, err := meteredLoad(f.db)
	settlementCheck(t, err)
	want := map[string]spec.EntryPort{"a": {Port: 21001, Endpoint: "10.1.0.1:43001"}, "ix": {Port: 21001, Endpoint: "10.1.0.2:45001"}}
	if len(g) != 1 || g[0].State != "paused" || !reflect.DeepEqual(g[0].Ports, want) {
		t.Fatal("incorrect pause reservations")
	}
	return f, g[0], opened
}

func TestMeteredLegacyPauseResumeAndRelease(t *testing.T) {
	f, g, opened := pausedMeteredSite(t)
	cur, err := current(f.db)
	settlementCheck(t, err)
	cur.Catalog.Services[0].Disabled = true
	submit(t, f.Server, cur.Catalog, cur.Revision)
	f.ack(t, "a")

	// Simulate a pre-upgrade grant without saved tuples, after a newer
	// unrelated catalog version has also been committed.
	legacy := *g
	legacy.Ports = nil
	settlementCheck(t, persist.Save(f.db, meteredKey, []meteredGrant{legacy}))
	opts := f.options
	settlementCheck(t, f.Close())
	reopened, err := Open(opts)
	settlementCheck(t, err)
	t.Cleanup(func() { reopened.Close() })
	reopened.stop()
	reopened.workers.Wait()
	f.Server = reopened
	// A recently restored database is not evidence that the old
	// listeners are still online. Reconnect both enrolled peers first.
	for _, id := range []string{"a", "ix"} {
		n, err := status(f.db, id)
		settlementCheck(t, err)
		if n.Online {
			t.Fatal("restart reused stale heartbeat", id)
		}
		f.ack(t, id)
	}
	cur, err = current(f.db)
	settlementCheck(t, err)
	recovered, err := meteredLoad(f.db)
	settlementCheck(t, err)
	if !reflect.DeepEqual(recovered[0].Ports, g.Ports) || !reflect.DeepEqual(cur.Plan.EntryHolds["first"].Ports, g.Ports) {
		t.Fatal("old disabled grant did not recover both mappings")
	}
	raw, err := json.Marshal(cur.Plan)
	settlementCheck(t, err)
	if len(cur.Plan.Listeners)+len(cur.Plan.Routes) != 0 || strings.Contains(string(raw), "43001") || strings.Contains(string(raw), g.ID) {
		t.Fatal("pause exposed a listener, route or private hold")
	}
	for _, id := range []string{"a", "ix"} {
		ports, err := planner.InspectPool(cur.Catalog, cur.Plan, id, "tcp")
		settlementCheck(t, err)
		if ports.Used != 0 || ports.Blocked != 1 || ports.Free != 2 {
			t.Fatal("paused port incorrectly advertised", id, ports)
		}
	}
	if _, err := f.preview("admin", 0, spec.Catalog{}, &opened); err == nil {
		t.Fatal("history resumed a paused grant")
	}
	candidate := cur.Catalog
	candidate.Services[0].Disabled = false
	candidate.Services[0].Port = 21001
	if _, err := f.preview("admin", cur.Revision, candidate, nil); err == nil {
		t.Fatal("explicit port reused an outstanding grant")
	}
	candidate.Services[0].Port = 0
	preview, err := f.preview("admin", cur.Revision, candidate, nil)
	settlementCheck(t, err)
	if preview.Plan.Routes[0].Port != 21000 {
		t.Fatal("ordinary disabled port was not released")
	}
	// A lower port is now free. Resume must not pick it instead.
	f.adjust(t, f.sponsor, 100)
	settlementCheck(t, f.meteredReconcile())
	finishMeteredChange(t, f)
	cur, err = current(f.db)
	settlementCheck(t, err)
	if !reflect.DeepEqual(meteredEntryPorts(cur.Plan, g), g.Ports) {
		t.Fatal("resume changed previously published endpoints")
	}
	f.adjust(t, f.sponsor, -100)
	settlementCheck(t, f.meteredReconcile())
	finishMeteredChange(t, f)
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		_, err := meteredChange(tx, meteredCommand{Action: "stop", ID: g.ID})
		return err
	}))
	settlementCheck(t, f.meteredReconcile())
	cur, err = current(f.db)
	settlementCheck(t, err)
	if len(cur.Plan.EntryHolds) != 0 {
		t.Fatal("terminated paused grant retained holds")
	}
	cur.Catalog.Services[0].Disabled = false
	cur.Catalog.Services[0].Port = 21001
	_, err = f.preview("admin", cur.Revision, cur.Catalog, nil)
	settlementCheck(t, err)
}

func TestMeteredHoldAcrossCatalogSelfServiceAndPurchase(t *testing.T) {
	f, _, _ := pausedMeteredSite(t)
	cur, err := current(f.db)
	settlementCheck(t, err)
	// A different Node can map a different local port to the same address.
	c := cur.Catalog
	c.Nodes = append(c.Nodes, spec.Node{ID: "sibling", Address: "10.1.0.1", Pool: "31000-31001", NAT: []spec.PortMap{{Port: 31000, External: 43001}}})
	c.Templates = append(c.Templates, spec.Template{ID: "new", Driver: "native", Protocol: "udp", Allow: []string{"10.1.0.1"}, Paths: []spec.Path{{Entry: "sibling"}}})
	c.Services = append(c.Services, spec.Service{ID: "next", TemplateID: "new", Target: "new.test:443", Port: 31000})
	if _, err = f.preview("admin", cur.Revision, c, nil); err == nil {
		t.Fatal("NAT endpoint collision accepted")
	}
	c.Services[2].Port = 0
	p, err := f.preview("admin", cur.Revision, c, nil)
	settlementCheck(t, err)
	for _, r := range p.Plan.Routes {
		if r.ServiceID == "next" && r.Port != 31001 {
			t.Fatal("automatic assignment reused NAT endpoint")
		}
	}
	c = cur.Catalog
	c.Mappings = []spec.Mapping{{ID: "blocked", Protocol: "tcp", Endpoint: "10.1.0.2:45001", Target: "new.test:443"}}
	if _, err = f.preview("admin", cur.Revision, c, nil); err == nil {
		t.Fatal("vendor mapping reused NAT endpoint")
	}

	grant := selfGrant{First: 21000, Last: 45002, Limit: 1, Templates: []selfOption{{"single", "A"}}, Destinations: []selfOption{{"dest", "B"}}}
	settlementCheck(t, f.selfGrantChange(nil, selfCommand{Account: f.user, Action: "grant", Revision: cur.Revision, Grant: &grant}))
	guest := testConsole(t, f.Server)
	rec := httptest.NewRecorder()
	settlementCheck(t, f.commerceSession(rec, f.user))
	guest.cookie = rec.Result().Cookies()[0]
	cmd := selfCommand{Account: f.user, Action: "create", Version: 1, Revision: cur.Revision, Name: "user", Template: selfHandle(f.user, "t", "single"), Destination: selfHandle(f.user, "d", "dest"), Port: 21001}
	body, err := json.Marshal(cmd)
	settlementCheck(t, err)
	guest.call(t, "POST /portal/selfservice", string(body), 409)
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		p, err := commerceOffer(tx, commercePlan{Name: "New", Template: "single", Destination: "dest", Days: 1, Price: 100, Public: true})
		if err == nil {
			f.plan = p.(commercePlan).ID
		}
		return err
	}))
	settlementCheck(t, f.buy())
	f.ack(t, "a")
	settlementCheck(t, f.commerceReconcile())
	cur, err = current(f.db)
	settlementCheck(t, err)
	if len(cur.Plan.Routes) != 2 || len(cur.Plan.EntryHolds) != 1 {
		t.Fatal("hold did not survive subscription purchase")
	}
	for _, r := range cur.Plan.Routes {
		if r.ServiceID != "ordinary" && r.Port != 21002 {
			t.Fatal("subscription took reserved port")
		}
	}
}
