package control

import (
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type stationFixture struct {
	*inventorySite
	View struct {
		Version int64
		Local   string
		Enabled bool
	}
	Approval stationGrant
	Policy   spec.HealthManifest
}

func stationFixtureAt(t *testing.T) *stationFixture {
	t.Helper()
	f, _ := productSite(t)
	v := &stationFixture{inventorySite: f}
	v.Policy = spec.HealthManifest{State: "ready", Trace: true, MTR: true, Iperf: true, Policy: spec.HealthPermission{Version: 1,
		Stations: []spec.HealthStation{{Address: "45.244.171.3", Port: 443, Methods: []string{"tcping", "ping", "mtr", "traceroute"}}},
		Iperf:    []spec.HealthIperf{{Address: "45.244.171.2", Port: 29080, Client: "45.244.171.4", Seconds: 30, Mbps: 10, MiB: 8}}}}
	customerHealthTick(t, f, "a", &spec.HealthReport{Manifest: &v.Policy}, "")
	v.Approval = stationGrant{Alias: "测试台", Accounts: []string{f.user}, Targets: []string{memberHash(v.Policy.Policy.Stations[0])}}
	v.refresh(t)
	return v
}
func (v *stationFixture) refresh(t *testing.T) {
	t.Helper()
	row, _ := v.admin.call(t, "GET /health-probes/access?node=a", "", 200)
	settlementCheck(t, json.Unmarshal(row, &v.View))
}
func (v *stationFixture) enable(t *testing.T, on bool) {
	t.Helper()
	inventoryPost(t, v.admin, "/health-probes/access", stationOperation{Action: "switch", Enabled: &on, Version: v.View.Version}, 200)
	v.refresh(t)
}
func (v *stationFixture) save(t *testing.T) {
	t.Helper()
	inventoryPost(t, v.admin, "/health-probes/access", stationOperation{Action: "save", Node: "a", Local: v.View.Local, Version: v.View.Version, Grant: &v.Approval}, 200)
	v.refresh(t)
}
func (v *stationFixture) grant(t *testing.T, allowed bool) {
	t.Helper()
	g := testCustomerGrant()
	g.AllowLookingGlass = allowed
	cmd := selfCommandAt(t, v.inventorySite, "grant")
	cmd.Grant = &g
	inventoryPost(t, v.admin, "/selfservice", cmd, 200)
}
func (v *stationFixture) read(t *testing.T) ([]customerStation, []stationTest) {
	t.Helper()
	var reply struct {
		Stations []customerStation
		Tests    []stationTest
	}
	raw, _ := v.alice.call(t, "GET "+customerTestsPath+"?account="+v.user, "", 200)
	settlementCheck(t, json.Unmarshal(raw, &reply))
	for _, secret := range []string{"node_id", "\"node\":", "stationApproval", v.sponsor, "10.1.", "entry_id", "local", "listeners"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("information disclosure", secret)
		}
	}
	return reply.Stations, reply.Tests
}
func (v *stationFixture) tick(t *testing.T, r *spec.HealthResult) *spec.HealthTask {
	return customerHealthTick(t, v.inventorySite, "a", &spec.HealthReport{Result: r}, "")
}
func (v *stationFixture) resetRates(t *testing.T) {
	t.Helper()
	v.mu.Lock()
	defer v.mu.Unlock()
	settlementCheck(t, v.db.Update(func(tx *sql.Tx) error {
		h, e := readCustomerTests(tx, v.user)
		if e != nil {
			return e
		}
		h.At = 1
		if e = persist.Save(tx, customerTestKey(v.user), h); e != nil {
			return e
		}
		b, e := readHealth(tx, "a")
		if e != nil {
			return e
		}
		b.StationAt = 1
		return b.save(tx, v.Server, "a")
	}))
}
func TestHealthStationApprovalAndRevocation(t *testing.T) {
	v := stationFixtureAt(t)
	empty := func() {
		t.Helper()
		if rows, tests := v.read(t); len(rows)+len(tests) > 0 {
			t.Fatal("unapproved station or history visible")
		}
	}
	v.grant(t, false)
	v.save(t)
	empty()
	v.enable(t, true)
	empty()
	v.grant(t, true)
	stations, _ := v.read(t)
	if len(stations) != 1 || stations[0].Alias != "测试台" || len(stations[0].Targets) != 1 || len(stations[0].Clients) != 0 {
		t.Fatal(stations)
	}
	id := stations[0].ID
	req := customerTestRequest{Action: "station", Account: v.user, Station: id, Target: "45.244.171.3", Port: 443, Method: "tcping", Key: identity.Random()}
	attempt := func(q customerTestRequest, code int) stationTest {
		t.Helper()
		raw := inventoryPost(t, v.alice, customerTestsPath, q, code)
		var r stationTest
		if code == 200 {
			settlementCheck(t, json.Unmarshal(raw, &r))
		}
		return r
	}
	leaked := req
	leaked.Account = v.sponsor
	inventoryPost(t, v.bob, customerTestsPath, leaked, 403)
	for _, host := range []string{"127.0.0.1", "10.0.0.1", "::ffff:45.244.171.3", "45.244.171.3:443", "45.244.171.0/24", "45.244.171.3,45.244.171.4", "a.customer.test", "-cmd"} {
		c := req
		c.Target = host
		attempt(c, 422)
	}
	c := req
	c.Port = 444
	attempt(c, 403)
	c = req
	c.Target = "45.244.171.4"
	attempt(c, 403)
	c = req
	c.Method = "custom"
	c.Port = 0
	attempt(c, 403)
	c = req
	c.Service = "ss-extra"
	attempt(c, 400)
	first := attempt(req, 200)
	if r := attempt(req, 200); r.ID != first.ID {
		t.Fatal("duplicate station task")
	}
	c = req
	c.Key = identity.Random()
	attempt(c, 429)
	sent := v.tick(t, nil)
	if sent == nil || sent.ID != first.ID || sent.Endpoint.Target != "45.244.171.3:443" {
		t.Fatal(sent)
	}
	v.tick(t, &spec.HealthResult{ID: first.ID, State: "running", Code: "running"})
	_, liveRows := v.read(t)
	if len(liveRows) != 1 || liveRows[0].Result.State != "running" {
		t.Fatal("running receipt consumed early", liveRows)
	}
	v.tick(t, &spec.HealthResult{ID: first.ID, State: "ok", Code: "reachable", LatencyMS: 5, Hops: []spec.HealthHop{{Index: 1, Sent: 3, Received: 2, MinMS: 4, MaxMS: 6, AverageMS: 5, JitterMS: 1}}})
	_, rows := v.read(t)
	if len(rows) != 1 || rows[0].Result.State != "ok" || rows[0].Result.Hops[0].Received != 2 {
		t.Fatal(rows)
	}
	v.resetRates(t)
	req.Key = identity.Random()
	second := attempt(req, 200)
	task := v.tick(t, nil)
	if task == nil || task.ID != second.ID {
		t.Fatal(task)
	}
	v.enable(t, false)
	empty()
	if r := v.tick(t, &spec.HealthResult{ID: second.ID, State: "ok", Code: "reachable"}); r != nil {
		t.Fatal("continued after revocation")
	}
	var canceled stationRecord
	settlementCheck(t, persist.Load(v.db, diagnosisKey(second.ID), &canceled))
	if canceled.Test.Result.Code != "authorization" {
		t.Fatal(canceled)
	}
	v.enable(t, true)
	v.grant(t, false)
	empty()
	v.grant(t, true)
	v.resetRates(t)
	req.Key = identity.Random()
	live := attempt(req, 200)
	v.tick(t, nil)
	inventoryPost(t, v.alice, customerTestsPath, customerTestRequest{Action: "cancel", Key: identity.Random(), Account: v.user, Station: id, ID: live.ID}, 200)
	_, rows = v.read(t)
	if !slices.ContainsFunc(rows, func(x stationTest) bool { return x.ID == live.ID && x.Result.Code == "cancelled" }) {
		t.Fatal("no cancellation receipt")
	}
	customerHealthTick(t, v.inventorySite, "a", &spec.HealthReport{Manifest: &spec.HealthManifest{State: "disabled"}}, "")
	empty()
	customerHealthTick(t, v.inventorySite, "a", &spec.HealthReport{Manifest: &v.Policy}, "")
	empty()
}
