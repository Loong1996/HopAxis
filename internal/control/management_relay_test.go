package control

import (
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/managementrelay"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/crypto/ssh"
)

func managementGet(t *testing.T, admin webClient) managementView {
	t.Helper()
	raw, _ := admin.call(t, "GET /management-relays", "", 200)
	var view managementView
	if err := json.Unmarshal(raw, &view); err != nil {
		t.Fatal(err)
	}
	return view
}

func managementPreviewToken(t *testing.T, admin webClient, change managementChange, want int) string {
	t.Helper()
	change.Review = managementGet(t, admin).Review
	raw, _ := admin.call(t, "POST /management-relays/preview", packageBody(t, change), want)
	if want != 200 {
		return ""
	}
	var reply struct {
		Approval string `json:"approval"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil || reply.Approval == "" {
		t.Fatal(err)
	}
	return packageBody(t, reply)
}

func managementApply(t *testing.T, admin webClient, change managementChange) managementView {
	t.Helper()
	token := managementPreviewToken(t, admin, change, 200)
	admin.call(t, "POST /management-relays/apply", token, 200)
	admin.call(t, "POST /management-relays/apply", token, 409)
	return managementGet(t, admin)
}

func TestManagementRelayPolicyAndSSHBinding(t *testing.T) {
	s, catalog := fixture(t)
	guest := testConsole(t, s)
	admin := guest.login(t)
	front := join(t, s, "a")
	report := spec.Report{Status: spec.NodeStatus{ID: "a", Version: "dev", Drivers: []string{"native"}}}
	exchange := func() spec.Reply {
		t.Helper()
		out, err := s.exchange(front, report)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if old := exchange(); old.ManagementRelay != nil || slices.Contains(old.Features, spec.ManagementRelayFeature) {
		t.Fatal("old client negotiated relays")
	}
	create := managementChange{Action: "create", Route: spec.ManagementRelayRoute{Node: "ix", Front: "a", Mode: "listen", Source: "192.0.2.7", Listen: "10.0.0.2:19181", Endpoint: "https://10.0.0.2:19181"}}
	managementPreviewToken(t, admin, create, 409)
	report.Status.Drivers = append(report.Status.Drivers, spec.ManagementRelayFeature, spec.ManagementRelayFrontFeature)
	if reply := exchange(); !slices.Contains(reply.Features, spec.ManagementRelayFeature) || reply.ManagementRelay != nil {
		t.Fatal("unexpected policy", reply)
	}
	token := managementPreviewToken(t, admin, create, 200)
	guest.login(t).call(t, "POST /management-relays/apply", token, 409)
	admin.call(t, "POST /management-relays/apply", token, 200)
	managementPreviewToken(t, admin, create, 409)
	view := managementGet(t, admin)
	if len(view.Paths) != 1 || len(view.Routes) != 1 || view.Routes[0].Ready || view.Paths[0].Primary != view.Routes[0].ID {
		t.Fatal(view)
	}
	primary := view.Routes[0].ID
	if err := guardManagementRelays(s.db, spec.Catalog{Nodes: catalog.Nodes[:1]}); err == nil {
		t.Fatal("removed bound IX")
	}
	if err := guardManagementListeners(s.db, spec.Plan{Listeners: []spec.Listener{{NodeID: "a", Protocol: "both", Port: 19181}}}); err == nil {
		t.Fatal("TCP conflict accepted")
	}
	if err := guardManagementListeners(s.db, spec.Plan{Listeners: []spec.Listener{{NodeID: "a", Protocol: "udp", Port: 19181}}}); err != nil {
		t.Fatal("blocked UDP", err)
	}
	controllerPlan := func(wantError bool) *relayInstallPlan {
		t.Helper()
		var plan *relayInstallPlan
		err := s.db.Update(func(tx *sql.Tx) error { var err error; plan, err = s.relayInstallPlan(tx, "ix"); return err })
		if (err != nil) != wantError {
			t.Fatal("SSH plan", wantError, err)
		}
		return plan
	}
	controllerPlan(true)
	cfg := exchange().ManagementRelay
	if cfg == nil || len(cfg.Routes) != 1 || len(cfg.Paths) != 0 {
		t.Fatal(cfg)
	}
	report.ManagementRelay = &spec.ManagementRelayReport{Revision: cfg.Revision, Routes: []spec.ManagementRelayStatus{{ID: primary, Ready: true, LatencyMS: 8}}}
	exchange()
	bound := controllerPlan(false)
	if bound.Endpoint != create.Route.Endpoint || len(bound.Prepare) > 0 {
		t.Fatal(bound)
	}
	view = managementGet(t, admin)
	if !view.Routes[0].Ready || view.Routes[0].LatencyMS != 8 {
		t.Fatal(view)
	}
	_, seed, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public, err := ssh.NewPublicKey(seed.Public())
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := ssh.FingerprintSHA256(public)
	reverse := managementChange{Action: "create", Route: spec.ManagementRelayRoute{Node: "ix", Front: "a", Mode: "reverse_ssh", Listen: "127.0.0.1:19183", SSHAddress: "192.0.2.9:22", HostFingerprint: fingerprint}}
	view = managementApply(t, admin, reverse)
	backup := view.Paths[0].Backup
	if backup == "" || view.Routes[1].Endpoint != "https://127.0.0.1:19183" {
		t.Fatal(view)
	}
	controllerPlan(true)
	cfg = exchange().ManagementRelay
	if cfg == nil || len(cfg.Routes) != 2 {
		t.Fatal(cfg)
	}
	report.ManagementRelay.Revision = cfg.Revision
	report.ManagementRelay.Routes = append(report.ManagementRelay.Routes, spec.ManagementRelayStatus{ID: backup, PublicKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(public))), Error: "ssh_auth"})
	exchange()
	raw, _ := admin.call(t, "GET /installation-config?node=ix", "", 200)
	var launch struct {
		Relays []installationRelay `json:"relays"`
		Trace  string              `json:"trace"`
	}
	if err := json.Unmarshal(raw, &launch); err != nil || launch.Trace != "" || len(launch.Relays) != 2 || launch.Relays[0].ID != primary || launch.Relays[1].ID != backup || strings.Contains(string(raw), fingerprint) || strings.Contains(string(raw), "ssh-ed25519") || strings.Contains(string(raw), "192.0.2.9:22") {
		t.Fatal("installation disclosed extra configuration", err)
	}
	minimal, _ := admin.call(t, "GET /installation-config?node=ix&relays=1", "", 200)
	if strings.Contains(string(minimal), "program") || strings.Contains(string(minimal), "trace") {
		t.Fatal("relay poll created a second trace")
	}
	pending := controllerPlan(false)
	if pending.HostFingerprint != fingerprint || len(pending.Prepare) != 1 || !strings.HasPrefix(pending.Prepare[0], "# HopAxis restricted relay enrollment v1\n") || pending.Review == bound.Review {
		t.Fatal("invalid SSH binding")
	}
	ready := func(scope string) (bool, error) {
		var result bool
		err := s.db.Update(func(tx *sql.Tx) error { var err error; result, err = s.relayInstallReady(tx, "ix", scope); return err })
		return result, err
	}
	if ok, err := ready(pending.Review); ok || err != nil {
		t.Fatal(ok, err)
	}
	report.ManagementRelay.Routes[1].Ready = true
	report.ManagementRelay.Routes[1].Error = ""
	exchange()
	if ok, err := ready(pending.Review); !ok || err != nil {
		t.Fatal(ok, err)
	}
	routeAPI := "GET /management-relays/" + backup + "/authorization"
	auth, _ := admin.call(t, routeAPI, "", 200)
	var scripts managementrelay.Authorization
	if json.Unmarshal(auth, &scripts) != nil || scripts.Prepare != pending.Prepare[0] || scripts.Remove == "" || strings.Contains(string(auth), "PRIVATE KEY") {
		t.Fatal("incorrect scope")
	}
	// A stale public key may authorize cleanup only. Turning off the
	// front's local flag must block setup and withdraw listener leases.
	report.Status.Drivers = slices.DeleteFunc(report.Status.Drivers, func(d string) bool { return d == spec.ManagementRelayFrontFeature })
	previous := report.ManagementRelay
	report.ManagementRelay = &spec.ManagementRelayReport{Revision: cfg.Revision}
	if inactive := exchange().ManagementRelay; inactive == nil || len(inactive.Routes) != 0 {
		t.Fatal("disabled front retained a listener lease")
	}
	admin.call(t, routeAPI, "", 409)
	controllerPlan(true)
	report.ManagementRelay = previous
	report.Status.Drivers = append(report.Status.Drivers, spec.ManagementRelayFrontFeature)
	exchange()
	swap := managementChange{Action: "path", Path: managementPath{Node: "ix", Primary: backup, Backup: primary}}
	approval := managementPreviewToken(t, admin, swap, 200)
	if err := persist.Save(s.db, sshActiveKey, map[string]string{"ix": "active"}); err != nil {
		t.Fatal(err)
	}
	admin.call(t, "POST /management-relays/apply", approval, 409)
	if err := persist.Save(s.db, sshActiveKey, map[string]string{}); err != nil {
		t.Fatal(err)
	}
	managementApply(t, admin, swap)
	if ok, err := ready(pending.Review); ok || err == nil {
		t.Fatal("stale approval")
	}
	other := controllerPlan(false)
	if other.Endpoint != "https://127.0.0.1:19183" {
		t.Fatal(other.Endpoint)
	}
	if _, err := s.registration("ix", true); err != nil {
		t.Fatal(err)
	}
	view = managementGet(t, admin)
	if len(view.Routes) != 0 || len(view.Paths) != 0 || len(view.Cleanup) != 1 || controllerPlan(false) != nil {
		t.Fatal(view)
	}
	cleared, _ := admin.call(t, routeAPI, "", 200)
	if strings.Contains(string(cleared), "prepare") || !strings.Contains(string(cleared), "remove") {
		t.Fatal("revoked setup script still available")
	}
	if cfg := exchange().ManagementRelay; cfg == nil || len(cfg.Routes) != 0 {
		t.Fatal("front assignment not cleared")
	}
	managementApply(t, admin, managementChange{Action: "ack_cleanup", ID: backup})
	admin.call(t, routeAPI, "", 404)
}

func TestManagementRelayPermissionAndCycle(t *testing.T) {
	f := permissionSite(t)
	key, _ := permissionKey(t, f, "write")
	operator := permissionStaff(t, f, "operator")
	for _, path := range []string{"GET /management-relays", "GET /management-relays/invalid/authorization", "POST /management-relays/preview", "POST /management-relays/apply"} {
		f.guest.call(t, path, "", 401)
		key.call(t, path, "", 403)
		operator.call(t, path, "", 403)
	}
	f.admin.call(t, "POST /management-relays/preview", `{"action":"create","route":{"target":"arbitrary"}}`, 400)
	f.report.Status.Drivers = append(f.report.Status.Drivers, spec.ManagementRelayFeature, spec.ManagementRelayFrontFeature)
	if _, err := f.exchange(f.peer, f.report); err != nil {
		t.Fatal(err)
	}
	route := spec.ManagementRelayRoute{Node: "ix", Front: "a", Mode: "listen", Listen: "127.0.0.1:19081", Source: "127.0.0.1", Endpoint: "https://127.0.0.1:19081"}
	managementApply(t, f.admin, managementChange{Action: "create", Route: route})
	ix := join(t, f.Server, "ix")
	ixReport := spec.Report{Status: spec.NodeStatus{ID: "ix", Drivers: f.report.Status.Drivers}}
	reply, err := f.exchange(ix, ixReport)
	if err != nil || reply.ManagementRelay == nil || len(reply.ManagementRelay.Paths) != 1 {
		t.Fatal(err, reply)
	}
	route.Front, route.Node = "ix", "a"
	managementPreviewToken(t, f.admin, managementChange{Action: "create", Route: route}, 422)
	route.Front, route.Node = "a", "ix"
	route.Source = "0.0.0.0/0"
	managementPreviewToken(t, f.admin, managementChange{Action: "create", Route: route}, 422)
	invalid := spec.ManagementRelayReport{Revision: reply.ManagementRelay.Revision, Error: "untrusted text"}
	ixReport.ManagementRelay = &invalid
	if _, err := f.exchange(ix, ixReport); err != nil {
		t.Fatal("invalid diagnostics interrupted heartbeat", err)
	}
	state := managementGet(t, f.admin)
	if len(state.Routes) != 1 || state.Paths[0].Error == invalid.Error {
		t.Fatal("accepted invalid report")
	}
}

func TestManagementRelayIdleCacheHasNoSteadyStateKVAndRollsBack(t *testing.T) {
	s, _ := fixture(t)
	peer := join(t, s, "a")
	report := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{"native", spec.ManagementRelayFeature, spec.ManagementRelayFrontFeature}}}
	if _, err := s.exchange(peer, report); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.managementRelays["a"]; entry == nil || entry.assignment != nil {
		t.Fatal("missing negative lookup")
	}
	// An absent transaction makes accidental steady-state KV operations
	// fail immediately. Other heartbeat work uses its own normal transaction.
	for i := 0; i < 200; i++ {
		var reply spec.Reply
		update, err := s.managementRelayExchange(nil, peer, s.heartbeat, report, &reply)
		if err != nil || update != nil || reply.ManagementRelay != nil {
			t.Fatal(err, update, reply)
		}
	}
	p, err := managementPolicies(s.db)
	if err != nil {
		t.Fatal(err)
	}
	before, err := managementPolicies(s.db)
	if err != nil {
		t.Fatal(err)
	}
	route := spec.ManagementRelayRoute{ID: "ABCDEFGHIJKLMNOPQRSTUVWXYZ", Front: "a", Node: "ix", Mode: "listen", Listen: "127.0.0.1:19181", Source: "127.0.0.1", Endpoint: "https://10.3.4.5:19181"}
	p.Routes = []spec.ManagementRelayRoute{route}
	p.Grants["a"], err = managementNodeKey(s.db, "a")
	if err != nil {
		t.Fatal(err)
	}
	p.Revision = 1
	change := managementChange{Action: "create", Route: route}
	abort := errors.New("rollback test")
	if err := s.db.Update(func(tx *sql.Tx) error {
		if err := s.saveManagementPolicy(tx, before, p, change); err != nil {
			return err
		}
		if s.managementRelays["a"] != nil {
			t.Fatal("uncommitted grant reached cache")
		}
		return abort
	}); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	if err := s.db.Update(func(tx *sql.Tx) error {
		var reply spec.Reply
		update, err := s.managementRelayExchange(tx, peer, s.heartbeat, report, &reply)
		if err != nil || update == nil || update.assignment != nil || reply.ManagementRelay != nil {
			t.Fatal(err, update, reply)
		}
		return s.saveManagementPolicy(tx, before, p, change)
	}); err != nil {
		t.Fatal(err)
	}
	report.ManagementRelay = &spec.ManagementRelayReport{Revision: 1, Routes: []spec.ManagementRelayStatus{{ID: route.ID, Ready: true}}}
	var update *managementCacheEntry
	if err := s.db.Update(func(tx *sql.Tx) error {
		var reply spec.Reply
		var err error
		update, err = s.managementRelayExchange(tx, peer, s.heartbeat, report, &reply)
		if err != nil || update == nil || reply.ManagementRelay == nil || len(reply.ManagementRelay.Routes) != 1 {
			t.Fatal(err, update, reply)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s.commitManagementCache("a", update)
	for i := 0; i < 200; i++ {
		report.ManagementRelay.Routes[0].LatencyMS = int64(i)
		var reply spec.Reply
		changed, err := s.managementRelayExchange(nil, peer, s.heartbeat, report, &reply)
		if err != nil || changed != nil || reply.ManagementRelay == nil || len(reply.ManagementRelay.Routes) != 1 {
			t.Fatal(err, changed, reply)
		}
	}
	report.ManagementRelay.Routes[0].Ready = false
	report.ManagementRelay.Routes[0].Error = "controller"
	if err := s.db.Update(func(tx *sql.Tx) error {
		changed, err := s.managementRelayExchange(tx, peer, s.heartbeat, report, &spec.Reply{})
		if err != nil || changed == nil || changed.saved.Report.Routes[0].Ready {
			t.Fatal("status transition not recorded", err)
		}
		return abort
	}); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	if !s.managementRelays["a"].saved.Report.Routes[0].Ready {
		t.Fatal("a rolled-back status leaked into the cache")
	}
	durable, err := managementReceiptFor(s.db, "a")
	if err != nil || !durable.Report.Routes[0].Ready {
		t.Fatal(err, durable)
	}
}

func TestManagementRelayRemovalWaitsForCurrentIXReceipt(t *testing.T) {
	s, _ := fixture(t)
	admin := testConsole(t, s).login(t)
	front := join(t, s, "a")
	ix := join(t, s, "ix")
	if _, err := s.exchange(front, spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{spec.ManagementRelayFeature, spec.ManagementRelayFrontFeature}}}); err != nil {
		t.Fatal(err)
	}
	create := func(port string) managementView {
		return managementApply(t, admin, managementChange{Action: "create", Route: spec.ManagementRelayRoute{
			Node: "ix", Front: "a", Listen: "10.0.0.2:" + port, Endpoint: "https://10.0.0.2:" + port, Source: "10.0.0.3", Mode: "listen"}})
	}
	create("19181")
	initial := create("19182")
	path := initial.Paths[0]
	if path.Primary == "" || path.Backup == "" {
		t.Fatal("expected both authorized paths")
	}
	report := spec.Report{Status: spec.NodeStatus{ID: "ix", Drivers: []string{spec.ManagementRelayFeature}}}
	send := func() spec.ManagementRelayConfig {
		t.Helper()
		resp, err := s.exchange(ix, report)
		if err != nil || resp.ManagementRelay == nil {
			t.Fatal(err, "no assignment")
		}
		return *resp.ManagementRelay
	}
	first := send()
	report.ManagementRelay = &spec.ManagementRelayReport{Revision: first.Revision, Active: path.Primary}
	send()
	if active := managementGet(t, admin).Paths[0].Active; active != path.Primary {
		t.Fatal("valid primary receipt not reflected")
	}
	// Removing a backup is unsafe until the IX acknowledges the replacement
	// policy, even if it happened to be using the same primary beforehand.
	after := managementApply(t, admin, managementChange{Action: "path", Path: managementPath{Node: "ix", Primary: path.Primary}})
	if after.Paths[0].Active != "" || after.Paths[0].Error != "pending" {
		t.Fatal("stale path advertised as active")
	}
	remove := managementChange{Action: "delete", ID: path.Backup}
	managementPreviewToken(t, admin, remove, 409)
	second := send()
	if second.Revision == first.Revision || len(second.Paths) != 1 {
		t.Fatal("missing replacement policy")
	}
	managementPreviewToken(t, admin, remove, 409)
	report.ManagementRelay.Revision = second.Revision
	for _, active := range []string{"", path.Backup, "ABCDEFGHIJKLMNOPQRSTUVWXYZ"} {
		report.ManagementRelay.Active = active
		send()
		managementPreviewToken(t, admin, remove, 409)
	}
	report.ManagementRelay.Active = path.Primary
	send()
	view := managementApply(t, admin, remove)
	if len(view.Routes) != 1 || view.Routes[0].ID != path.Primary {
		t.Fatal("wrong relay removed")
	}
}

func TestManagementRelayTCPNegotiationAndRouting(t *testing.T) {
	s, err := Open(Options{DataDir: t.TempDir(), Password: "testing-credential-2026", Version: "dev", Advertise: "https://panel.example:9800", NodeTCP: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if job := submit(t, s, spec.Catalog{Nodes: []spec.Node{{ID: "a", Address: "10.0.0.1"}, {ID: "ix", Address: "10.0.0.2"}}}, 0); job.Status != "succeeded" {
		t.Fatal(job)
	}
	front := join(t, s, "a")
	admin := testConsole(t, s).login(t)
	p := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{"native", spec.ManagementRelayFeature, spec.ManagementRelayFrontFeature}}}
	send := func() *spec.ManagementRelayConfig {
		reply, err := s.exchange(front, p)
		if err != nil {
			t.Fatal(err)
		}
		return reply.ManagementRelay
	}
	send()
	tcp := managementChange{Action: "create", Route: spec.ManagementRelayRoute{Node: "ix", Front: "a", Mode: "listen", Source: "10.0.0.2", Listen: "10.0.0.1:19182", Endpoint: "tcp://10.0.0.1:19182"}}
	managementPreviewToken(t, admin, tcp, 409)
	stop, err := s.StartNodeListeners()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if s.nodeTCPPort() == 0 {
		t.Fatal("TCP port not published")
	}
	managementPreviewToken(t, admin, tcp, 409) // old front
	p.Status.Drivers = append(p.Status.Drivers, spec.ManagementRelayTCPFeature)
	send()
	view := managementApply(t, admin, tcp)
	primary := view.Paths[0].Primary
	cfg := send()
	if cfg == nil || cfg.TCPPort != s.nodeTCPPort() || len(cfg.Routes) != 1 || cfg.Routes[0].ID != primary {
		t.Fatalf("bad TCP grant %#v", cfg)
	}
	ix := join(t, s, "ix")
	r := spec.Report{Status: spec.NodeStatus{ID: "ix", Drivers: []string{"native", spec.ManagementRelayFeature}}}
	if legacy, e := s.exchange(ix, r); e != nil || legacy.ManagementRelay != nil {
		t.Fatal("TCP given to an older IX", e)
	}
	r.Status.Drivers = append(r.Status.Drivers, spec.ManagementRelayTCPFeature)
	if reply, e := s.exchange(ix, r); e != nil || reply.ManagementRelay == nil || len(reply.ManagementRelay.Paths) != 1 ||
		reply.ManagementRelay.Paths[0].Endpoint != tcp.Route.Endpoint || reply.ManagementRelay.TCPPort != 0 {
		t.Fatal("bad IX assignment", e)
	}
	tls := tcp
	tls.Route.Listen = "10.0.0.1:19181"
	tls.Route.Endpoint = "https://10.0.0.1:19181"
	view = managementApply(t, admin, tls)
	if view.Paths[0].Backup != "" {
		t.Fatal("TLS silently added as backup to TCP")
	}
	change := managementChange{Action: "path", Path: managementPath{Node: "ix", Primary: primary, Backup: view.Routes[1].ID}}
	managementPreviewToken(t, admin, change, 422)
	change.Path.Backup = ""
	change.Path.Failback = true
	managementPreviewToken(t, admin, change, 422)
	change.Path = managementPath{Node: "ix", DirectTCP: true}
	managementApply(t, admin, change)
	next, e := s.exchange(ix, r)
	want := "tcp://panel.example:" + strconv.Itoa(int(s.nodeTCPPort()))
	if e != nil || next.ManagementRelay == nil || next.ManagementRelay.Direct != want || len(next.ManagementRelay.Paths) != 0 {
		t.Fatal("unexpected direct TCP selection", e, next.ManagementRelay)
	}
	p.Status.Drivers[3] = spec.ManagementRelayTCPFrontOnly
	if cfg := send(); cfg == nil || cfg.TCPPort != s.nodeTCPPort() || len(cfg.Routes) != 2 {
		t.Fatal("locally fixed front was unable to relay IX traffic", cfg)
	}
	r.Status.Drivers[2] = spec.ManagementRelayTCPFrontOnly
	if locked, e := s.exchange(ix, r); e != nil || locked.ManagementRelay != nil {
		t.Fatal("changed a locally fixed IX to TCP", e)
	}
	p.Status.Drivers = p.Status.Drivers[:3]
	if cfg := send(); cfg == nil || cfg.TCPPort != 0 || len(cfg.Routes) != 1 || cfg.Routes[0].TCP() {
		t.Fatal("TCP grant survived downgrade", cfg)
	}
}
