package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Only the authenticated fixture reports observations. No socket is opened
// against any of the operator-policy literals.
func managedCalendarFixture(t *testing.T) (*Server, webClient, func(*spec.HealthReport, *spec.ProbeResult) spec.Reply, spec.HealthManifest) {
	t.Helper()
	s, c := fixture(t)
	peer := join(t, s, "a")
	c.Templates = []spec.Template{{ID: "t", Driver: "native", Protocol: "tcp", Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "a"}}}}
	c.Services = []spec.Service{{ID: "web", TemplateID: "t", Target: "status.example.test:443", Port: 20111}}
	submit(t, s, c, 1)
	a, e := read[spec.Assignment](s.db, "SELECT body FROM assignments WHERE id=?", "a")
	settlementCheck(t, e)
	tick := func(h *spec.HealthReport, p *spec.ProbeResult) spec.Reply {
		t.Helper()
		r, e := s.exchange(peer, spec.Report{Operation: a.Operation, Applied: a.Generation, Status: spec.NodeStatus{ID: "a", Revision: a.Revision, Drivers: []string{"native", spec.HealthFeature}, Resources: &spec.Resources{AppliedGeneration: a.Generation, SampledAt: time.Now()}}, HealthChecks: h, Probe: p})
		settlementCheck(t, e)
		return r
	}
	m := spec.HealthManifest{State: "ready", Policy: spec.HealthPermission{Version: 1, Managed: []spec.HealthSite{
		{Service: "web", Prefix: "https://status.example.test/health/", Address: "45.244.171.3"},
		{Service: "unmanaged", Prefix: "https://status.example.test/health/", Address: "45.244.171.3"},
	}, Checks: []spec.HealthEndpoint{{Kind: "ping", Target: "45.244.171.3"}}}}
	tick(&spec.HealthReport{Manifest: &m}, nil)
	return s, testConsole(t, s).login(t), tick, m
}
func qualityGET(t *testing.T, c webClient, params string) qualityData {
	t.Helper()
	data, _ := c.call(t, "GET /observe/calendar?"+params, "", 200)
	var out qualityData
	settlementCheck(t, json.Unmarshal(data, &out))
	return out
}
func TestHealthManagedSiteOrderAndScope(t *testing.T) {
	s, admin, tick, manifest := managedCalendarFixture(t)
	req := healthRequest{Node: "a", Action: "save", Version: healthViewForTest(t, admin, "a").Version}
	ep := spec.HealthEndpoint{Kind: "https", Target: "https://status.example.test/health/ready", Address: "45.244.171.3"}
	req.Check = &healthCheckSpec{Alias: "状态", Endpoint: ep, Managed: "web", Expected: 204, Interval: 60, TimeoutMS: 800, Failures: 2, Recoveries: 2}
	healthWriteForTest(t, admin, req, 403)
	req.Confirm = true
	req.Check.Managed = "unmanaged"
	healthWriteForTest(t, admin, req, 403)
	req.Check.Managed = "web"
	req.Check.Endpoint.Target = "https://status.example.test/admin"
	healthWriteForTest(t, admin, req, 403)
	req.Check.Endpoint = ep
	req.Check.Interval = 30
	healthWriteForTest(t, admin, req, 422)
	req.Check.Interval = 60
	view := healthWriteForTest(t, admin, req, 200)
	id := view.Checks[0].ID
	cmd := tick(nil, nil).HealthChecks
	if cmd == nil || cmd.Task == nil || cmd.Task.Endpoint != ep || cmd.Task.Managed != "web" {
		t.Fatal("no managed task", cmd)
	}
	tick(&spec.HealthReport{Result: &spec.HealthResult{ID: cmd.Task.ID, State: "ok", Code: "reachable", HTTP: 204, LatencyMS: 18}}, nil)
	healthWriteForTest(t, admin, healthRequest{Action: "retest", Node: "a", Version: view.Version, ID: id, Confirm: true}, 429)
	hist := qualityGET(t, admin, "scope=check&node=a&check="+id)
	if len(hist.Points) != 1 || hist.Points[0].Sum != 18 || hist.Points[0].OK != 1 {
		t.Fatal(hist)
	}
	req.Check = &healthCheckSpec{Alias: "本机", Endpoint: manifest.Policy.Checks[0], Interval: 60, TimeoutMS: 800, Failures: 1, Recoveries: 2}
	req.Version = view.Version
	view = healthWriteForTest(t, admin, req, 200)
	second := view.Checks[1].ID
	order := healthRequest{Action: "reorder", Version: view.Version, Node: "a", Order: []string{id, id}}
	healthWriteForTest(t, admin, order, 422)
	order.Order = []string{second, id}
	healthWriteForTest(t, admin, order, 200)
	healthWriteForTest(t, admin, order, 409)
	saved, e := readHealth(s.db, "a")
	settlementCheck(t, e)
	if saved.Checks[0].ID != second || saved.Checks[1].ID != id || len(saved.Checks[1].History) != 1 {
		t.Fatal("lost order or history")
	}
	manifest.Policy.Managed = nil
	tick(&spec.HealthReport{Manifest: &manifest}, nil)
	if healthViewForTest(t, admin, "a").Checks[1].Enabled {
		t.Fatal("stale delegation")
	}
	admin.call(t, "GET /observe/calendar?scope=check&node=a&check="+id, "", 404)
}
func TestQualityCalendarPathsAndRetention(t *testing.T) {
	s, admin, tick, _ := managedCalendarFixture(t)
	testConsole(t, s).call(t, "GET /observe/calendar?scope=host&node=a", "", 401)
	now := time.Now().UTC()
	first := now.AddDate(0, 0, -29).Format(time.DateOnly)
	expiry := now.AddDate(0, 0, -30).Format(time.DateOnly)
	const q = "&service_id=web&entry=a&kind=tcp"
	admin.call(t, "POST /observe/tests", `{"kind":"tcp","service_id":"web","entry":"a"}`, 200)
	probe := tick(nil, nil).Probe
	if probe == nil {
		t.Fatal("probe missing")
	}
	tick(nil, &spec.ProbeResult{ID: probe.ID, Status: "done", Attempts: 3, Received: 2, Average: 12.5})
	for _, scope := range []string{"path", "segment&index=0", "service", "template"} {
		d := qualityGET(t, admin, "scope="+scope+q)
		if len(d.Dates) != 30 || len(d.Points) != 1 || d.Points[0].Sum != 25 || d.Points[0].Failed != 1 || d.Points[0].OK != 2 {
			t.Fatal(scope, d)
		}
	}
	admin.call(t, "GET /observe/calendar?scope=segment&index=5"+q, "", 422)
	admin.call(t, "GET /observe/calendar?scope=group"+q, "", 422)
	key := qualityKey(expiry, "expired")
	settlementCheck(t, s.db.Update(func(tx *sql.Tx) error {
		if err := persist.Save(tx, key, 1); err != nil {
			return err
		}
		if err := trimQuality(tx, now); err != nil {
			return err
		}
		old := now.AddDate(0, 0, -29).Truncate(24 * time.Hour)
		if err := sampleQualityHosts(tx, old); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE nodes SET status=?, token='', expires=0 WHERE id=?", []byte("{}"), "a"); err != nil {
			return err
		}
		for _, m := range []int{1, 2, 4, 1439} {
			if err := sampleQualityHosts(tx, old.Add(time.Duration(m)*time.Minute)); err != nil {
				return err
			}
		}
		return nil
	}))
	var n int
	if !errors.Is(persist.Load(s.db, key, &n), sql.ErrNoRows) {
		t.Fatal("expired data retained")
	}
	host := qualityGET(t, admin, "scope=host&node=a&date="+first)
	if !slices.Equal(host.Offline, [][2]int{{1, 3}, {4, 5}, {1439, 1440}}) || host.Dates[0].OK != 1 || host.Dates[0].Failed != 4 {
		t.Fatal(host)
	}
	admin.call(t, "GET /observe/calendar?scope=host&node=a&date="+expiry, "", 422)
	admin.call(t, "POST /observe/calendar", `{"days":31,"confirm":true}`, 422)
	admin.call(t, "POST /observe/calendar", `{"days":7,"confirm":true}`, 200)
	admin.call(t, "POST /observe/calendar", `{"days":30,"confirm":true}`, 409)
	admin.call(t, "POST /observe/calendar", `{"days":30,"version":1,"confirm":true}`, 200)
	admin.call(t, "GET /observe/calendar?scope=host&node=a&date="+first, "", 422)
}
func TestHealthPublicDNSAuthorization(t *testing.T) {
	v := stationFixtureAt(t)
	m := v.Policy
	m.Policy.Public = []string{"youtube"}
	customerHealthTick(t, v.inventorySite, "a", &spec.HealthReport{Manifest: &m}, "")
	const api = "/health-probes/public"
	inventoryPost(t, v.admin, api, publicRequest{Action: "settings", Settings: &publicSettings{Enabled: true, Cache: 60}, Confirm: true}, 200)
	run := publicRequest{Action: "run", Version: 1, Node: "a", CompareDNS: true, Services: []string{"youtube"}, Confirm: true}
	inventoryPost(t, v.admin, api, run, 403)
	m.Policy.ReferenceDNS = "45.244.171.4"
	customerHealthTick(t, v.inventorySite, "a", &spec.HealthReport{Manifest: &m}, "")
	inventoryPost(t, v.admin, api, run, 200)
	task := v.tick(t, nil)
	for i, dns := range []string{"different", "malformed-secret"} {
		if task == nil || !task.CompareDNS || task.Family != 4+2*i {
			t.Fatal("wrong reference task")
		}
		task = v.tick(t, &spec.HealthResult{ID: task.ID, State: "ok", HTTP: 200, Code: "public_reachable", DNS: dns})
	}
	raw, _ := v.admin.call(t, "GET "+api+"?node=a", "", 200)
	if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), m.Policy.ReferenceDNS) || !strings.Contains(string(raw), `"dns":"different"`) || !strings.Contains(string(raw), `"code":"invalid"`) {
		t.Fatal(string(raw))
	}
}

func TestQualityGroupChildren(t *testing.T) {
	f, g := groupFixture(t)
	groupApply(t, f, groupPreview(t, f, "create", g, 200))
	groupSettle(t, f, false)
	cur, e := current(f.s.db)
	settlementCheck(t, e)
	var sample probeInput
	count := 0
	at := time.Now().UTC().AddDate(0, 0, -22)
	settlementCheck(t, f.s.db.Update(func(tx *sql.Tx) error {
		for _, path := range cur.Plan.Routes {
			if !isForwardChild(path.ServiceID) {
				continue
			}
			sample = probeInput{ServiceID: path.ServiceID, Entry: path.Entry, Kind: "tcp"}
			run := probeRun{Fingerprint: routeSignature(cur, sample), Quality: qualityRollups(cur, sample), Summary: probeSummary{
				probeInput: sample, ID: path.ServiceID + "-" + path.Entry, Created: at, Finished: true,
				Steps: []probeStep{{Result: spec.ProbeResult{Attempts: 3, Received: 2, Average: 15}}},
			}}
			if err := run.saveQuality(tx); err != nil {
				return err
			}
			count++
		}
		return nil
	}))
	if count < 2 {
		t.Fatal("group has no compiled child routes")
	}
	d := qualityGET(t, f.admin, "scope=group&service_id="+sample.ServiceID+"&entry="+sample.Entry+"&kind=tcp&date="+at.Format(time.DateOnly))
	if len(d.Points) != 1 || d.Points[0].OK != count*2 || d.Points[0].Failed != count || d.Points[0].Sum != float64(count*30) {
		t.Fatal("incorrect weighted group totals", count, d.Points)
	}
}
