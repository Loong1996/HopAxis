package control

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func stationV24(t *testing.T) *stationFixture {
	t.Helper()
	v := stationFixtureAt(t)
	v.grant(t, true)
	v.Approval.Domains = map[string]string{v.Approval.Targets[0]: "probe.customer.test"}
	v.Approval.Clients = []stationClient{{Account: v.user, Permit: memberHash(v.Policy.Policy.Iperf[0])}}
	v.save(t)
	v.enable(t, true)
	return v
}

func TestCustomerNetworkAddressAndDomains(t *testing.T) {
	v := stationV24(t)
	view := "GET " + customerTestsPath + "?account=" + v.user
	raw, _ := v.alice.call(t, view+"&view=client", "", 200, func(r *http.Request) {
		r.Header.Set("X-Forwarded-For", "45.244.171.15")
		r.Header.Set("Forwarded", "for=45.244.171.15")
	})
	if !bytes.Contains(raw, []byte("127.0.0.1")) || bytes.Contains(raw, []byte("45.244.")) {
		t.Fatal(string(raw))
	}
	v.bob.call(t, view+"&view=client", "", 401)
	for _, suffix := range []string{"&view=inspect", "&view=inspect&station=a&service=b", "&view=client&target=abc", "&view=client&service=x", "&view=client&view=client", "&station=a"} {
		v.alice.call(t, view+suffix, "", 400)
	}
	for _, host := range []string{"localhost", "*.customer.test", "ftp://x.test", "probe.customer.test:22", "PROBE.customer.test", "192.168.0.1", "service.internal"} {
		g := v.Approval
		g.Domains = map[string]string{g.Targets[0]: host}
		inventoryPost(t, v.admin, "/health-probes/access", stationOperation{Action: "save", Node: "a", Version: v.View.Version, Local: v.View.Local, Grant: &g}, 422)
	}
	stations, _ := v.read(t)
	if len(stations) != 1 || stations[0].Domains["probe.customer.test"] != "45.244.171.3" {
		t.Fatal(stations)
	}
	station := stations[0]
	url := "&view=inspect&station=" + station.ID
	raw, _ = v.alice.call(t, view+url, "", 200)
	for _, bad := range []string{"45.244.", "127.0.", "node_id", station.ID, "29080", "listeners", "operation"} {
		if strings.Contains(string(raw), bad) {
			t.Fatal("sensitive inspection", string(raw))
		}
	}
	if !bytes.Contains(raw, []byte("资源样本")) || !bytes.Contains(raw, []byte("检测权限")) {
		t.Fatal(string(raw))
	}
	v.bob.call(t, "GET "+customerTestsPath+"?account="+v.sponsor+url, "", 403)
	req := customerTestRequest{Account: v.user, Action: "station", Station: station.ID, Method: "tcping", Port: 443, Key: identity.Random()}
	for _, name := range []string{"probe.customer.test.", "x.probe.customer.test", "probe.customer.test:443", "probe.customer.test/", "probe.customer.test\n", "probe.internal"} {
		req.Target = name
		inventoryPost(t, v.alice, customerTestsPath, req, 422)
	}
	req.Target = "probe.customer.test"
	req.Port = 22
	inventoryPost(t, v.alice, customerTestsPath, req, 403)
	req.Port = 443
	inventoryPost(t, v.alice, customerTestsPath, req, 200)
	task := v.tick(t, nil)
	if task == nil || task.Endpoint.Target != "45.244.171.3:443" || task.Endpoint.Kind != "tcping" {
		t.Fatal(task)
	}
	_, tests := v.read(t)
	if len(tests) != 1 || tests[0].Target != req.Target || tests[0].Pinned != "45.244.171.3" {
		t.Fatal(tests)
	}
	v.Approval.Domains = nil
	v.save(t)
	v.alice.call(t, view+url, "", 403)
	if v.tick(t, nil) != nil {
		t.Fatal("revoked alias still active")
	}
	if _, tests = v.read(t); len(tests) > 0 {
		t.Fatal("old history survived authorization change")
	}
}

func TestCustomerNetworkInspectRule(t *testing.T) {
	f := selfBatchSite(t)
	service := productCreate(t, f, manualSelfSource, 21000)
	url := "&view=inspect&service=" + service
	check := "GET " + customerTestsPath + "?account="
	f.bob.call(t, check+f.sponsor+url, "", 403)
	for _, id := range []string{"a", "ix"} {
		a, e := read[spec.Assignment](f.db, "SELECT body FROM assignments WHERE id=?", id)
		settlementCheck(t, e)
		cpu, low := 95.77, 30.0
		st := spec.NodeStatus{ID: id, Revision: a.Revision, Drivers: []string{"native", "limits-v1", spec.SharedFeature, spec.SelfTargetFeature, "transport-v1", spec.RestartFeature, spec.HealthFeature}, Resources: &spec.Resources{CPU: &cpu, Memory: &low, Disk: &low, SampledAt: time.Now(), Addresses: []string{"10.23.45.67"}}}
		reply, e := f.exchange(f.peers[id], spec.Report{Applied: a.Generation, Operation: a.Operation, Status: st})
		settlementCheck(t, e)
		if reply.HealthChecks != nil && reply.HealthChecks.Task != nil {
			t.Fatal("unexpected task")
		}
	}
	raw, _ := f.alice.call(t, check+f.user+url, "", 200)
	var out networkInspection
	settlementCheck(t, json.Unmarshal(raw, &out))
	if out.Scope != "rule" || !slices.ContainsFunc(out.Checks, func(c networkCheck) bool { return c.Title == "CPU" && c.State == "warn" }) {
		t.Fatal(out)
	}
	for _, bad := range []string{"95.77", "10.23.45.67", "45.244.", "operation", "template", "listener_id", "node_id", f.sponsor} {
		if bytes.Contains(raw, []byte(bad)) {
			t.Fatal("private field", bad)
		}
	}
	if task := customerHealthTick(t, f, "a", nil, service); task != nil {
		t.Fatal("inspection created a job")
	}
	raw, _ = f.alice.call(t, check+f.user+url, "", 200)
	if !bytes.Contains(raw, []byte("当前禁止自测")) {
		t.Fatal(string(raw))
	}
	inventoryPost(t, f.admin, "/selfservice", selfCommandAt(t, f, "disable"), 200)
	f.alice.call(t, check+f.user+url, "", 403)
}

func TestCustomerNetworkBroadGrantSkipsFinal(t *testing.T) {
	f := selfBatchSite(t)
	id := productCreate(t, f, manualSelfSource, 21000)
	cur, _ := selfCurrent(t, f)
	for _, node := range []string{"a", "ix"} {
		customerHealthTick(t, f, node, nil, "")
	}
	cmd := customerTestRequest{Action: "diagnose", Account: f.user, Service: id, Revision: cur.Revision, Key: identity.Random()}
	var out diagnosisView
	settlementCheck(t, json.Unmarshal(inventoryPost(t, f.alice, customerTestsPath, cmd, 200), &out))
	if !slices.ContainsFunc(out.Steps, func(step diagnosisStep) bool {
		return step.Role == "final" && step.Code == "target_grant" && step.State == "unavailable"
	}) {
		t.Fatal("broad target approval", out)
	}
	for _, id := range []string{"a", "ix"} {
		b, e := readHealth(f.db, id)
		settlementCheck(t, e)
		for _, job := range b.Queue {
			if job.Task.Binding != nil && job.Task.Binding.Role == "final" {
				t.Fatal("queued a subnet-only target")
			}
		}
	}
}

func TestCustomerNetworkIperfLease(t *testing.T) {
	v := stationV24(t)
	rows, _ := v.read(t)
	station := rows[0]
	q := customerTestRequest{Action: "iperf3", Station: station.ID, Client: station.Clients[0].ID, Account: v.user, Key: identity.Random()}
	other := q
	other.Account = v.sponsor
	inventoryPost(t, v.bob, customerTestsPath, other, 403)
	extra := q
	extra.Port = 29081
	inventoryPost(t, v.alice, customerTestsPath, extra, 400)
	extra = q
	extra.Client = identity.Random()
	inventoryPost(t, v.alice, customerTestsPath, extra, 403)
	create := func() stationTest {
		var out stationTest
		settlementCheck(t, json.Unmarshal(inventoryPost(t, v.alice, customerTestsPath, q, 200), &out))
		return out
	}
	test := create()
	if create().ID != test.ID || test.Expires-test.At != 30 {
		t.Fatal("replayed or invalid lease")
	}
	task := v.tick(t, nil)
	if task == nil || task.ID != test.ID || task.Iperf == nil || *task.Iperf != v.Policy.Policy.Iperf[0] {
		t.Fatal(task)
	}
	for _, code := range []string{"listening", "running"} {
		r := v.tick(t, &spec.HealthResult{ID: test.ID, State: "running", Code: code})
		_, tests := v.read(t)
		if r == nil || r.ID != task.ID || len(tests) != 1 || tests[0].Result.Code != code {
			t.Fatalf("progress %s: %+v", code, tests)
		}
	}
	cancel := customerTestRequest{Action: "cancel", Key: identity.Random(), Account: v.user, Station: station.ID, ID: test.ID}
	inventoryPost(t, v.alice, customerTestsPath, cancel, 200)
	if v.tick(t, &spec.HealthResult{ID: test.ID, State: "ok", Code: "reachable", Bytes: 1024, DurationMS: 500}) != nil || create().Result.Code != "cancelled" {
		t.Fatal("late report after cancellation")
	}
	v.resetRates(t)
	q.Key = identity.Random()
	newTest := create()
	v.tick(t, nil)
	v.tick(t, &spec.HealthResult{ID: newTest.ID, State: "ok", Code: "reachable", Bytes: 9 << 20, DurationMS: 500})
	if create().Result.Code != "invalid" {
		t.Fatal("accepted excessive receipt")
	}
}

func TestCustomerNetworkIperfWindow(t *testing.T) {
	s, _ := fixture(t)
	attempt := func(account string, when int64, ok bool) {
		t.Helper()
		err := s.db.Update(func(tx *sql.Tx) error { return reserveIperf(tx, account, "a", when) })
		if (err == nil) != ok {
			t.Fatalf("iperf window account %s time %d got %v", account, when, err)
		}
	}
	for i := range 12 {
		attempt("one", 3600+int64(i*10), true)
	}
	attempt("one", 7199, false)
	for i := range 12 {
		attempt("two", 4000+int64(i*10), true)
	}
	attempt("three", 7199, false)
	attempt("one", 7200, true)
}

func TestCustomerNetworkBrowser(t *testing.T) {
	engine := os.Getenv("HOPAXIS_TEST_NETWORK_UI")
	if engine != "chromium" && engine != "webkit" {
		t.Skip("set HOPAXIS_TEST_NETWORK_UI=chromium|webkit")
	}
	v := stationV24(t)
	productCreate(t, v.inventorySite, manualSelfSource, 21000)
	v.tick(t, nil)
	args, _ := json.Marshal([]string{engine, strings.TrimSuffix(v.alice.base, "/api/v2"), v.alice.cookie.Value, v.admin.cookie.Value})
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-B", "testdata/customer_network.py")
	cmd.Stdin = bytes.NewReader(args)
	out, e := cmd.CombinedOutput()
	if e != nil {
		t.Fatalf("%v\n%s", e, out)
	}
	t.Log(string(out))
}
