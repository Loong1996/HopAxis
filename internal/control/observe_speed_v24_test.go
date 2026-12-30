package control

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func speedBrowser(t *testing.T, admin webClient, view string) bool {
	t.Helper()
	engine := os.Getenv("HOPAXIS_TEST_NETWORK_UI")
	if engine != "chromium" && engine != "webkit" {
		return false
	}
	args, _ := json.Marshal([]string{engine, strings.TrimSuffix(admin.base, "/api/v2"), admin.cookie.Value, view})
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-B", "testdata/observe_speed.py")
	cmd.Stdin = bytes.NewReader(args)
	out, e := cmd.CombinedOutput()
	if e != nil {
		t.Fatalf("%v\n%s", e, out)
	}
	t.Log(string(out))
	return true
}

func TestSpeedStopScope(t *testing.T) {
	f := permissionSite(t)
	staff := permissionStaff(t, f, "observer")
	key, _ := permissionKey(t, f, "write")
	for _, client := range []webClient{staff, key} {
		client.call(t, "POST /observe/speed/stop", `{"id":"someone-else"}`, 403)
		client.call(t, "GET /observe/carriers", "", 403)
	}
}

func TestSpeedLongAuthorizationAndStop(t *testing.T) {
	s, c := fixture(t)
	a, b := join(t, s, "a"), join(t, s, "ix")
	c.Templates = []spec.Template{{ID: "route", Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}, Driver: "native", Protocol: "both", Allow: []string{"127.0.0.1"}}}
	c.Services = []spec.Service{{ID: "svc", TemplateID: "route", Port: 10003, Target: "127.0.0.1:7001"}}
	submit(t, s, c, 1)
	guest := testConsole(t, s)
	admin := guest.login(t)
	tick := func(id string, extended bool, result *spec.ProbeResult) *spec.ProbeCommand {
		t.Helper()
		assignment, e := read[spec.Assignment](s.db, "SELECT body FROM assignments WHERE id=?", id)
		settlementCheck(t, e)
		peer := a
		if id == "ix" {
			peer = b
		}
		st := spec.NodeStatus{ID: id, Revision: assignment.Revision, Drivers: []string{"native"}, Resources: &spec.Resources{Speed: true, Chain: true, AppliedGeneration: assignment.Generation, ProbePort: 30001}}
		if extended {
			st.Drivers = append(st.Drivers, spec.LongSpeedFeature)
		}
		reply, e := s.exchange(peer, spec.Report{Status: st, Applied: assignment.Generation, Operation: assignment.Operation, Probe: result})
		settlementCheck(t, e)
		return reply.Probe
	}
	tick("ix", false, nil)
	tick("a", true, nil)
	profile := &spec.SpeedProfile{Seconds: 30, Mbps: 3}
	params := map[string]any{"kind": "tcp-chain-rate", "revision": 2, "service_id": "svc", "entry": "a", "load": profile}
	inventoryPost(t, admin, "/observe/tests", params, 409)
	tick("ix", true, nil)
	profile.Mbps = 36
	inventoryPost(t, admin, "/observe/tests", params, 400)
	profile.Mbps = 3
	var start probeSummary
	settlementCheck(t, json.Unmarshal(inventoryPost(t, admin, "/observe/tests", params, 200), &start))
	if start.Expires.Sub(start.Created) != 80*time.Second || start.Speed.Bytes != 11250000 {
		t.Fatal(start)
	}
	receiver := tick("ix", true, nil)
	if receiver == nil || !receiver.ExtendedSpeed() {
		t.Fatal(receiver)
	}
	tick("ix", true, &spec.ProbeResult{ID: receiver.ID, Status: "ready"})
	sender := tick("a", true, nil)
	if sender == nil || sender.Speed.Profile.Seconds != 30 {
		t.Fatal(sender)
	}
	tick("ix", true, &spec.ProbeResult{ID: receiver.ID, Status: "running", Upload: longReading()})
	const stop = "/observe/speed/stop"
	body := map[string]string{"id": start.ID}
	inventoryPost(t, guest, stop, body, 401)
	inventoryPost(t, admin, stop, map[string]string{"id": "old"}, 409)
	inventoryPost(t, admin, stop, map[string]string{"id": start.ID, "node": "ix"}, 400)
	if !speedBrowser(t, admin, "observe") {
		inventoryPost(t, admin, stop, body, 200)
	}
	inventoryPost(t, admin, stop, body, 409)
	if tick("ix", true, nil) != nil || tick("a", true, nil) != nil {
		t.Fatal("redelivery after cancellation")
	}
	raw, _ := admin.call(t, "GET /observe/tests?live="+start.ID, "", 200)
	var history []probeSummary
	settlementCheck(t, json.Unmarshal(raw, &history))
	if len(history) != 1 || !history[0].Finished || !history[0].Speed.Cancelled || history[0].Steps[0].Result.Upload.Bytes != longReading().Bytes || bytes.Contains(raw, []byte(receiver.Secret)) {
		t.Fatal(string(raw))
	}
}

func longReading() *spec.Throughput {
	return &spec.Throughput{Bytes: 750000, Seconds: 2, Mbps: 3, Samples: []spec.SpeedSample{{Bytes: 350000, ElapsedUS: 1000000}, {Bytes: 750000, ElapsedUS: 2000000}}}
}

func TestSpeedLongCarrierRecovery(t *testing.T) {
	s, c := fixture(t)
	a, b := join(t, s, "a"), join(t, s, "ix")
	c.Templates = []spec.Template{{ID: "managed", Protocol: "both", Driver: "gost", Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}}}
	submit(t, s, c, 1)
	admin := testConsole(t, s).login(t)
	const endpoint = "/observe/carriers"
	get := func(suffix string) carrierView {
		t.Helper()
		raw, _ := admin.call(t, "GET "+endpoint+suffix, "", 200)
		var out carrierView
		settlementCheck(t, json.Unmarshal(raw, &out))
		return out
	}
	path := get("").Branches[0].Path
	tick := func(id string, extended bool, sample *spec.CarrierResult) *spec.CarrierCommand {
		t.Helper()
		peer := a
		if id == "ix" {
			peer = b
		}
		r := spec.Report{Status: spec.NodeStatus{ID: id, Drivers: []string{"native", "gost-relay", spec.HealthFeature, spec.CarrierFeature}}, Carrier: sample}
		if extended {
			r.Status.Drivers = append(r.Status.Drivers, spec.LongSpeedFeature)
		}
		r.HealthChecks = &spec.HealthReport{Manifest: &spec.HealthManifest{State: "ready", Policy: spec.HealthPermission{Version: 1, Carriers: []spec.CarrierPath{path}}}}
		reply, e := s.exchange(peer, r)
		settlementCheck(t, e)
		return reply.Carrier
	}
	tick("a", true, nil)
	tick("ix", false, nil)
	info := get("")
	branch := info.Branches[0]
	q := carrierRequest{Action: "enable", Version: info.Version, Revision: info.Revision, Branch: branch.ID, Signature: branch.Signature, Protocol: "tcp", Confirm: true}
	inventoryPost(t, admin, endpoint, q, 200)
	q.Action = "preview"
	q.Mode = "speed"
	q.Profile = spec.SpeedProfile{Mbps: 3, Seconds: 30}
	q.Version = get("").Version
	inventoryPost(t, admin, endpoint, q, 409)
	tick("ix", true, nil)
	start := func() string {
		t.Helper()
		var preview struct{ Ticket string }
		settlementCheck(t, json.Unmarshal(inventoryPost(t, admin, endpoint, q, 200), &preview))
		var row carrierSummary
		settlementCheck(t, json.Unmarshal(inventoryPost(t, admin, endpoint, carrierRequest{Action: "start", Ticket: preview.Ticket, Confirm: true}, 200), &row))
		if row.Expires.Sub(row.Created) != 88*time.Second || row.Bytes != 11250000 {
			t.Fatal(row)
		}
		tick("a", true, nil)
		tick("ix", true, nil)
		ready := &spec.CarrierResult{ID: row.ID, Phase: "ready"}
		tick("a", true, ready)
		tick("ix", true, ready)
		if cmd := tick("a", true, ready); cmd == nil || !cmd.Start || cmd.Profile != q.Profile {
			t.Fatal(cmd)
		}
		tick("ix", true, &spec.CarrierResult{ID: row.ID, Phase: "running", Upload: longReading()})
		live := get("?live=" + row.ID)
		if live.Active == nil || live.Active.Upload == nil || live.Active.Upload.Bytes != longReading().Bytes || len(live.History) != 0 {
			t.Fatal(live)
		}
		return row.ID
	}
	id := start()
	s.carrierTick(time.Now())
	saved, e := loadCarriers(s.db)
	settlementCheck(t, e)
	if saved.Pending == nil || saved.Pending.Upload == nil || saved.Pending.ID != id {
		t.Fatal("checkpoint missing")
	}
	// Simulate loss of the ephemeral keys. Recovery can only publish a
	// partial result. It cannot rebuild the old command or reopen sockets.
	s.mu.Lock()
	s.carrier = carrierRuntime{}
	s.mu.Unlock()
	s.carrierTick(time.Now())
	restored := get("")
	if restored.Active != nil || len(restored.History) != 1 || restored.History[0].Code != "interrupted" || restored.History[0].Upload.Bytes != longReading().Bytes {
		t.Fatal(restored)
	}
	if tick("a", true, nil) != nil {
		t.Fatal("reissued interrupted credentials")
	}
	id = start()
	if !speedBrowser(t, admin, "carrier-tests") {
		inventoryPost(t, admin, endpoint, carrierRequest{Action: "stop", ID: id}, 200)
	}
	last := get("").History[0]
	if last.ID != id || last.Status != "cancelled" || last.Upload == nil {
		t.Fatal(last)
	}
}
