package control

import (
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func kernelAPI[T any](t *testing.T, admin webClient, endpoint string, body any, code int) T {
	t.Helper()
	var result T
	input := ""
	if body != nil {
		b, e := json.Marshal(body)
		if e != nil {
			t.Fatal(e)
		}
		input = string(b)
	}
	b, _ := admin.call(t, endpoint, input, code)
	if code == 200 {
		if e := json.Unmarshal(b, &result); e != nil {
			t.Fatal(e)
		}
	}
	return result
}
func kernelReportFixture(t *testing.T, s *Server, peer *x509.Certificate) spec.Report {
	t.Helper()
	status := spec.NodeStatus{ID: peer.Subject.CommonName, Version: "dev", Drivers: []string{"native", "gost-relay", "maint-v1", spec.KernelFeature}}
	report := spec.Report{Status: status}
	handshake, e := s.exchange(peer, report)
	if e != nil || !slices.Contains(handshake.Features, spec.KernelFeature) || handshake.Kernels != nil {
		t.Fatal(e, handshake)
	}
	v := spec.KernelInventory{OS: "linux", Arch: "arm64", Manifest: strings.Repeat("a", 64), Allowed: []string{"install", "upgrade", "remove"}, Offline: true}
	for _, name := range spec.KernelNames() {
		item := spec.KernelStatus{Driver: name, State: "missing"}
		switch name {
		case "native", "gost-relay":
			item.State, item.Version = "ready", "dev"
		case "realm":
			item.Latest = "2.9.6"
		case "gost":
			item.Latest = "3.3.3"
		}
		v.Items = append(v.Items, item)
	}
	report.Kernels = &spec.KernelReport{KernelInventory: v, Checked: time.Now().UTC()}
	if _, e = s.exchange(peer, report); e != nil {
		t.Fatal(e)
	}
	return report
}

func queueKernelTest(t *testing.T, c webClient, action string, drivers ...string) kernelJob {
	t.Helper()
	req := kernelRequest{Action: action}
	for _, name := range drivers {
		req.Targets = append(req.Targets, spec.KernelTarget{Node: "a", Driver: name})
	}
	p := kernelAPI[kernelPreview](t, c, "POST /kernels/preview", req, 200)
	req.Review = p.Review
	if len(p.Impact) > 0 {
		kernelAPI[kernelDirectory](t, c, "POST /kernels/apply", req, 422)
		req.ConfirmImpact = true
	}
	result := kernelAPI[kernelDirectory](t, c, "POST /kernels/apply", req, 200)
	if len(result.Tasks) != 1 {
		t.Fatal(result)
	}
	return result.Tasks[0]
}

func TestKernelReviewAuthorizationAndStatus(t *testing.T) {
	s, _ := fixture(t)
	guest := testConsole(t, s)
	guest.call(t, "GET /kernels", "", 401)
	admin := guest.login(t)
	admin.call(t, "POST /kernels/preview", `{"action":"install","url":"https://invalid.example"}`, 400)
	peer := join(t, s, "a")
	old := kernelAPI[kernelDirectory](t, admin, "GET /kernels?node=a", nil, 200)
	if len(old.Nodes) != 1 || old.Nodes[0].Supported {
		t.Fatal("legacy node was writable")
	}
	req := kernelRequest{Action: "install", Targets: []spec.KernelTarget{{Node: "a", Driver: "realm"}}}
	kernelAPI[kernelPreview](t, admin, "POST /kernels/preview", req, 409)
	r := kernelReportFixture(t, s, peer)
	p := kernelAPI[kernelPreview](t, admin, "POST /kernels/preview", req, 200)
	if p.Targets[0].Version != "2.9.6" || p.Review == "" {
		t.Fatal(p)
	}
	req.Review = p.Review
	other := guest.login(t)
	kernelAPI[kernelDirectory](t, other, "POST /kernels/apply", req, 409)
	drift := req
	drift.Targets = []spec.KernelTarget{{Node: "a", Driver: "gost"}}
	kernelAPI[kernelDirectory](t, admin, "POST /kernels/apply", drift, 409)
	r.Kernels.Allowed = []string{"remove"}
	if _, err := s.exchange(peer, r); err != nil {
		t.Fatal(err)
	}
	kernelAPI[kernelDirectory](t, admin, "POST /kernels/apply", req, 409)
	r.Kernels.Allowed = []string{"install"}
	if _, err := s.exchange(peer, r); err != nil {
		t.Fatal(err)
	}
	req.Review = kernelAPI[kernelPreview](t, admin, "POST /kernels/preview", req, 200).Review
	first := kernelAPI[kernelDirectory](t, admin, "POST /kernels/apply", req, 200)
	again := kernelAPI[kernelDirectory](t, admin, "POST /kernels/apply", req, 200)
	if len(first.Tasks) != 1 || len(again.Tasks) != 1 || first.Tasks[0].ID != again.Tasks[0].ID {
		t.Fatal("duplicate task")
	}
	if e := s.queueMaintenance(maintRequest{Action: "proxy", Proxy: "direct", Nodes: []string{"a"}}); e == nil {
		t.Fatal("maintenance raced kernel task")
	}
	kernelAPI[kernelPreview](t, admin, "POST /kernels/preview", req, 409)
	rep, e := s.exchange(peer, r)
	if e != nil || rep.Kernels == nil || rep.Kernels.Task == nil || rep.Kernels.Task.ID != first.Tasks[0].ID {
		t.Fatal("job not offered", e)
	}
	r.Kernels.Receipt = &spec.KernelReceipt{ID: first.Tasks[0].ID, State: "succeeded"}
	if _, e = s.exchange(peer, r); e != nil {
		t.Fatal(e)
	}
	result := kernelAPI[kernelDirectory](t, admin, "GET /kernels", nil, 200)
	if result.Tasks[0].Status != "failed" {
		t.Fatal("accepted a success without a capability", result.Tasks)
	}
}

func TestKernelRequirementsCancelAndReplacement(t *testing.T) {
	s, _ := fixture(t)
	peer := join(t, s, "a")
	r := kernelReportFixture(t, s, peer)
	admin := testConsole(t, s).login(t)
	plan := spec.Plan{Listeners: []spec.Listener{
		{NodeID: "a", Driver: "gost", Tunnel: &spec.Tunnel{}}, {NodeID: "a", Driver: "gost"},
		{NodeID: "a", Driver: "realm"}, {NodeID: "a", Driver: "realm"}, {NodeID: "a", Driver: "native"},
	}}
	missing, e := s.kernelRequirements(s.db, plan)
	if e != nil || len(missing) != 2 || missing[0].Driver != "gost" || !missing[0].CanInstall || missing[1].Driver != "realm" {
		t.Fatal(missing, e)
	}
	pending := queueKernelTest(t, admin, "install", "realm", "gost")
	for _, body := range []string{"", "null", "[]", `{"unknown":true}`, "{} {}"} {
		admin.call(t, "POST /kernels/"+pending.ID+"/cancel", body, 400)
	}
	admin.call(t, "POST /kernels/"+pending.ID+"/cancel", "{}", 200)
	again := queueKernelTest(t, admin, "install", "realm")
	if _, e = s.exchange(peer, r); e != nil {
		t.Fatal(e)
	}
	admin.call(t, "POST /kernels/"+again.ID+"/cancel", "{}", 200)
	rep, e := s.exchange(peer, r)
	if e != nil || rep.Kernels == nil || rep.Kernels.Cancel != again.ID {
		t.Fatal(rep, e)
	}
	r.Kernels.Receipt = &spec.KernelReceipt{ID: again.ID, State: "cancelled"}
	if _, e = s.exchange(peer, r); e != nil {
		t.Fatal(e)
	}
	report := kernelAPI[kernelDirectory](t, admin, "GET /kernels?node=a", nil, 200)
	if len(report.Tasks) != 2 || report.Tasks[0].Status != "cancelled" || report.Tasks[1].Status != "cancelled" {
		t.Fatal(report)
	}
	queueKernelTest(t, admin, "install", "realm")
	if _, e = s.registration("a", true); e != nil {
		t.Fatal(e)
	}
	replacement := join(t, s, "a")
	kernelReportFixture(t, s, replacement)
	report = kernelAPI[kernelDirectory](t, admin, "GET /kernels?node=a", nil, 200)
	if report.Tasks[0].Status != "failed" {
		t.Fatal("job transferred to replacement")
	}
}

func TestKernelActiveGuardAndExpiry(t *testing.T) {
	s, _ := fixture(t)
	peer := join(t, s, "a")
	r := kernelReportFixture(t, s, peer)
	a := testConsole(t, s).login(t)
	for i := range r.Kernels.Items {
		v := &r.Kernels.Items[i]
		if v.Driver == "realm" {
			v.Active, v.Managed, v.Version, v.State = 2, true, "2.9.6", "ready"
		}
	}
	r.Status.Drivers = append(r.Status.Drivers, "realm")
	if _, err := s.exchange(peer, r); err != nil {
		t.Fatal(err)
	}
	req := kernelRequest{Action: "remove", Targets: []spec.KernelTarget{{Node: "a", Driver: "realm"}}}
	kernelAPI[kernelPreview](t, a, "POST /kernels/preview", req, 409)
	req.Action = "install"
	p := kernelAPI[kernelPreview](t, a, "POST /kernels/preview", req, 200)
	if len(p.Targets) != 0 || len(p.Skipped) != 1 {
		t.Fatal("reinstall of ready kernel")
	}
	job := queueKernelTest(t, a, "repair", "realm")
	if !job.Restart {
		t.Fatal("no impact confirmation")
	}
	if _, err := s.exchange(peer, r); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Update(func(tx *sql.Tx) error {
		q, e := activeKernels(tx)
		if e != nil {
			return e
		}
		w := q["a"]
		w.Job.Expires = time.Now().Add(-time.Minute)
		q["a"] = w
		return persist.Save(tx, kernelQueueKey, q)
	}); err != nil {
		t.Fatal(err)
	}
	r.Kernels.Receipt = &spec.KernelReceipt{ID: job.ID, State: "succeeded"}
	if _, err := s.exchange(peer, r); err != nil {
		t.Fatal(err)
	}
	out := kernelAPI[kernelDirectory](t, a, "GET /kernels", nil, 200)
	if out.Tasks[0].Status != "expired" {
		t.Fatal(out.Tasks)
	}
}

func TestKernelBatchAuthorizationAndMutualExclusion(t *testing.T) {
	s, _ := fixture(t)
	a, ix := join(t, s, "a"), join(t, s, "ix")
	first, second := kernelReportFixture(t, s, a), kernelReportFixture(t, s, ix)
	admin := testConsole(t, s).login(t)
	req := kernelRequest{Action: "install", Targets: []spec.KernelTarget{{Node: "a", Driver: "realm"}, {Node: "ix", Driver: "gost"}}}
	approve := func() {
		req.Review = kernelAPI[kernelPreview](t, admin, "POST /kernels/preview", req, 200).Review
	}
	assertEmpty := func() {
		t.Helper()
		if got := kernelAPI[kernelDirectory](t, admin, "GET /kernels", nil, 200); len(got.Tasks) != 0 {
			t.Fatal("queued a partial batch", got.Tasks)
		}
	}
	// A grant on the entry does not authorize a hop. Losing permission on
	// either node invalidates the previously reviewed batch atomically.
	approve()
	second.Kernels.Allowed = []string{"upgrade"}
	if _, e := s.exchange(ix, second); e != nil {
		t.Fatal(e)
	}
	kernelAPI[kernelDirectory](t, admin, "POST /kernels/apply", req, 409)
	kernelAPI[kernelPreview](t, admin, "POST /kernels/preview", req, 409)
	assertEmpty()
	second.Kernels.Allowed = []string{"install"}
	if _, e := s.exchange(ix, second); e != nil {
		t.Fatal(e)
	}
	approve()
	if e := s.queueMaintenance(maintRequest{Nodes: []string{"ix"}, Action: "proxy", Proxy: "direct"}); e != nil {
		t.Fatal(e)
	}
	kernelAPI[kernelDirectory](t, admin, "POST /kernels/apply", req, 409)
	assertEmpty()
	reply, e := s.exchange(ix, second)
	if e != nil || reply.Maintenance == nil {
		t.Fatal("unrelated maintenance was displaced", e)
	}
	second.Maintenance = &spec.MaintenanceReceipt{ID: reply.Maintenance.ID, ProxyMode: "direct"}
	if _, e = s.exchange(ix, second); e != nil {
		t.Fatal(e)
	}
	second.Maintenance = nil
	approve()
	tasks := kernelAPI[kernelDirectory](t, admin, "POST /kernels/apply", req, 200)
	if len(tasks.Tasks) != 2 {
		t.Fatal(tasks.Tasks)
	}
	if err := s.queueMaintenance(maintRequest{Nodes: []string{"a", "ix"}, Action: "proxy", Proxy: "system"}); err == nil {
		t.Fatal("conflicting cross-node operation")
	}
	for _, target := range []struct {
		peer       *x509.Certificate
		report     spec.Report
		successful bool
	}{{a, first, true}, {ix, second, false}} {
		r := target.report
		result, e := s.exchange(target.peer, r)
		if e != nil || result.Kernels == nil || result.Kernels.Task == nil {
			t.Fatal(e, result)
		}
		cmd := result.Kernels.Task
		if len(cmd.Targets) != 1 || cmd.Targets[0].Node != r.Status.ID {
			t.Fatal("scope leaked to another node", cmd)
		}
		r.Kernels.Receipt = &spec.KernelReceipt{ID: cmd.ID, State: "failed", Error: "fixture failure"}
		if target.successful {
			r.Kernels.Receipt = &spec.KernelReceipt{ID: cmd.ID, State: "succeeded"}
			r.Status.Drivers = append(r.Status.Drivers, "realm")
			for i := range r.Kernels.Items {
				item := &r.Kernels.Items[i]
				if item.Driver == "realm" {
					item.State, item.Version, item.Managed = "ready", "2.9.6", true
				}
			}
		}
		if _, e = s.exchange(target.peer, r); e != nil {
			t.Fatal(e)
		}
	}
	history := kernelAPI[kernelDirectory](t, admin, "GET /kernels", nil, 200)
	seen := map[string]string{}
	for _, task := range history.Tasks {
		seen[task.Node] = task.Status
	}
	if len(seen) != 2 || seen["a"] != "succeeded" || seen["ix"] != "failed" {
		t.Fatal("one failure erased another node's result", seen)
	}
}
