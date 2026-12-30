package control

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPlanKernelScopeTargetsOnlyManagedHosts(t *testing.T) {
	before := snapshot{Plan: spec.Plan{
		Listeners: []spec.Listener{
			{ID: "ix-shared", NodeID: "ix", Driver: "realm"},
			{ID: "unused", NodeID: "unrelated", Driver: "realm"},
		},
	}}
	after := snapshot{Plan: spec.Plan{Listeners: append(slices.Clone(before.Plan.Listeners),
		spec.Listener{ID: "edge", NodeID: "entry", Driver: "realm"}),
		Routes: []spec.Route{{ListenerIDs: []string{"edge", "ix-shared"}, Target: "customer.test:443"}},
	}}
	after.Catalog.Templates = []spec.Template{
		{ID: "direct", Driver: "gost", Paths: []spec.Path{{Entry: "direct", Mapping: "vendor"}}},
		{ID: "via", Driver: "gost", Paths: []spec.Path{{Entry: "before", Hops: []string{"transit"},
			HopCandidates: [][]string{{"backup", "transit"}}}}, Policy: &spec.ExitPolicy{Exits: []string{"exit"}}},
	}
	var names []string
	for _, l := range kernelScope(before, after).Listeners {
		names = append(names, l.NodeID+"/"+spec.ListenerKernel(l))
	}
	slices.Sort(names)
	expected := []string{"backup/gost-relay", "before/gost-relay", "direct/gost", "entry/realm", "exit/gost-relay", "ix/realm", "transit/gost-relay"}
	if !slices.Equal(names, expected) {
		t.Fatalf("unexpected install scope %v", names)
	}
}

func TestPlanKernelReviewBoundToSessionAndNode(t *testing.T) {
	s, c := fixture(t)
	g := testConsole(t, s)
	admin := g.login(t)
	other := g.login(t)
	peer := join(t, s, "a")
	report := kernelReportFixture(t, s, peer)
	c.Templates = []spec.Template{{ID: "test", Driver: "realm", Protocol: "tcp", Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "a"}}}}
	input := map[string]any{"revision": 1, "catalog": c}
	p := kernelAPI[consolePreview](t, admin, "POST /plans", input, 200)
	if len(p.Requirements) != 1 || !p.Requirements[0].CanInstall || p.Requirements[0].Node != "a" {
		t.Fatal("template did not report the missing engine")
	}
	url := "POST /plans/" + p.ID + "/apply"
	other.call(t, url, "{}", 409)
	report.Kernels.Allowed = nil
	if _, err := s.exchange(peer, report); err != nil {
		t.Fatal(err)
	}
	admin.call(t, url, "{}", 409)
	p = kernelAPI[consolePreview](t, admin, "POST /plans", input, 200)
	if len(p.Requirements) != 1 || p.Requirements[0].CanInstall || !p.Requirements[0].CanRefresh {
		t.Fatal("stale install authorization")
	}
	key := kernelAPI[struct{ Token string }](t, admin, "POST /keys", map[string]string{"name": "sdk", "scope": "write"}, 200)
	api := g
	api.token = key.Token
	raw, _ := api.call(t, "POST /plans", packageBody(t, input), 200)
	if strings.Contains(string(raw), "kernel_requirements") || strings.Contains(string(raw), "manifest") {
		t.Fatal("internal install information in SDK response")
	}
	admin.call(t, "POST /plans/"+p.ID+"/apply", "{}", 200) // Saving a template starts no listeners.
}

func TestQueuedKernelGrantChanges(t *testing.T) {
	s, c := fixture(t)
	s.stop()
	s.workers.Wait()
	admin := testConsole(t, s).login(t)
	a := join(t, s, "a")
	r := kernelReportFixture(t, s, a)
	ix := join(t, s, "ix")
	ixReport := kernelReportFixture(t, s, ix)
	c.EntryGroups = []spec.EntryGroup{{ID: "edge", Name: "entry", Nodes: []string{"a"}}}
	c.Templates = []spec.Template{{ID: "test", EntryGroup: "edge", GroupPath: &spec.Path{}, Driver: "realm", Protocol: "tcp", Allow: []string{"127.0.0.1"}}}
	submit(t, s, c, 1)
	batch := batchCall[batchPreview](t, admin, "/preview", `{"revision":2,"operation":"add","items":[{"add":{"template_id":"test","port":24001,"target":"127.0.0.1:8900"}}]}`)
	if len(batch.Requirements) != 1 || !batch.Requirements[0].CanInstall || batch.Requirements[0].Node != "a" || batch.Items[0].State != "failed" {
		t.Fatal("background enrollment did not report the missing driver")
	}
	r.Kernels.Allowed = []string{"upgrade"}
	if _, err := s.exchange(a, r); err != nil {
		t.Fatal(err)
	}
	admin.call(t, "POST /batch-tasks/apply", packageBody(t, map[string]string{"ticket": batch.Ticket}), 409)
	var expansion struct {
		Ticket  string                   `json:"ticket"`
		Missing []spec.KernelRequirement `json:"kernel_requirements"`
	}
	b, _ := admin.call(t, "POST /member-rollouts/preview", `{"revision":2,"group":"edge","members":[{"node":"ix"}]}`, 200)
	if err := json.Unmarshal(b, &expansion); err != nil || !slices.ContainsFunc(expansion.Missing, func(k spec.KernelRequirement) bool { return k.Node == "ix" && k.CanInstall }) {
		t.Fatal("candidate should report its missing engine", err)
	}
	ixReport.Kernels.Manifest = strings.Repeat("b", 64)
	if _, err := s.exchange(ix, ixReport); err != nil {
		t.Fatal(err)
	}
	admin.call(t, "POST /member-rollouts/apply", packageBody(t, map[string]string{"ticket": expansion.Ticket}), 409)
	cur, err := current(s.db)
	if err != nil || cur.Revision != 2 || len(cur.Catalog.Services) != 0 {
		t.Fatal("stale approval modified the catalog", err)
	}
}

func TestQueuedBuiltinIgnoresLateInventory(t *testing.T) {
	s, _ := fixture(t)
	a := join(t, s, "a")
	r := spec.Report{Status: spec.NodeStatus{ID: "a", Version: "dev", Drivers: []string{"native", "gost-relay", "maint-v1"}}}
	if _, err := s.exchange(a, r); err != nil {
		t.Fatal(err)
	}
	plan := spec.Plan{Listeners: []spec.Listener{
		{NodeID: "a", Driver: "native"},
		{NodeID: "a", Driver: "gost", Tunnel: &spec.Tunnel{}},
	}}
	approval, err := approvedKernels(s.db, plan)
	if err != nil {
		t.Fatal(err)
	}
	report := kernelReportFixture(t, s, a)
	if err := approval.check(s.db); err != nil {
		t.Fatalf("first inventory blocked a built-in-only batch: %v", err)
	}
	report.Kernels.Manifest = strings.Repeat("b", 64)
	report.Kernels.Allowed = nil
	if _, err := s.exchange(a, report); err != nil {
		t.Fatal(err)
	}
	if err := approval.check(s.db); err != nil {
		t.Fatalf("unrelated package permissions blocked the batch: %v", err)
	}
	report.Status.Version = "v2.3.0"
	if _, err := s.exchange(a, report); err != nil {
		t.Fatal(err)
	}
	if err := approval.check(s.db); err == nil {
		t.Fatal("node binary update was ignored")
	}
}
