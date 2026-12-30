package control

import (
	"crypto/x509"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type memberSite struct {
	s     *Server
	admin webClient
	peers map[string]*x509.Certificate
}

func newMemberSite(t *testing.T) *memberSite {
	t.Helper()
	s, c := fixture(t)
	// Drive the scheduler explicitly so preflight, delivery and compensation
	// are deterministic even under the race detector.
	s.stop()
	s.workers.Wait()
	f := &memberSite{s: s, admin: testConsole(t, s).login(t), peers: map[string]*x509.Certificate{}}
	c.Nodes = append(c.Nodes,
		spec.Node{ID: "ready", Address: "192.0.2.3"},
		spec.Node{ID: "offline", Address: "192.0.2.4"},
		spec.Node{ID: "busy", Address: "192.0.2.5"})
	c.EntryGroups = []spec.EntryGroup{{ID: "edge", Name: "入口", Nodes: []string{"a"}}}
	submit(t, s, c, 1)
	for _, id := range []string{"a", "ix", "ready", "busy"} {
		f.peers[id] = join(t, s, id)
	}
	c.Templates = []spec.Template{
		{ID: "primary", EntryGroup: "edge", GroupPath: &spec.Path{}, Driver: "native", Protocol: "tcp", Allow: []string{"127.0.0.1"}},
		{ID: "other", Paths: []spec.Path{{Entry: "busy"}}, Driver: "native", Protocol: "tcp", Allow: []string{"127.0.0.1"}},
	}
	c.Services = []spec.Service{
		{ID: "svc", TemplateID: "primary", Port: 20001, Target: "127.0.0.1:31415"},
		{ID: "hold", TemplateID: "other", Port: 20001, Target: "127.0.0.1:31416"},
	}
	j := submit(t, s, c, 2)
	for _, id := range j.Nodes {
		f.report(t, id, false)
	}
	return f
}

func (f *memberSite) report(t *testing.T, id string, reject bool) {
	t.Helper()
	a, err := read[spec.Assignment](f.s.db, "SELECT body FROM assignments WHERE id=?", id)
	if err != nil {
		t.Fatal(err)
	}
	r := spec.Report{Status: spec.NodeStatus{ID: id, Drivers: []string{"native", "gost-relay"}}}
	if reject {
		r.Rejected, r.Status.Error = a.Generation, "模拟端口占用"
	} else {
		r.Applied, r.Operation = a.Generation, a.Operation
	}
	if _, err = f.s.exchange(f.peers[id], r); err != nil {
		t.Fatal(err)
	}
}

func (f *memberSite) preview(t *testing.T, members string) string {
	t.Helper()
	data, _ := f.admin.call(t, "POST /member-rollouts/preview", `{"revision":3,"group":"edge","members":`+members+`}`, 200)
	var out struct {
		Ticket  string
		Members []memberView
	}
	if err := json.Unmarshal(data, &out); err != nil || out.Ticket == "" || len(out.Members) == 0 {
		t.Fatal(string(data), err)
	}
	if len(f.s.plans) != 0 {
		t.Fatal("internal preview leaked")
	}
	return `{"ticket":"` + out.Ticket + `"}`
}

func (f *memberSite) call(t *testing.T, endpoint, body string) map[string]memberView {
	t.Helper()
	data, _ := f.admin.call(t, endpoint, body, 200)
	var out []memberView
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(string(data), err)
	}
	m := map[string]memberView{}
	for _, row := range out {
		m[row.Node] = row
	}
	return m
}

func TestMemberRolloutRecoveryAndIsolation(t *testing.T) {
	f := newMemberSite(t)
	ticket := f.preview(t, `[{"node":"offline"},{"node":"busy"},{"node":"ready","paths":{"primary":{"hops":["ix"]}}}]`)
	rows := f.call(t, "POST /member-rollouts/apply", ticket)
	f.admin.call(t, "POST /member-rollouts/apply", ticket, 409)
	if !strings.Contains(rows["busy"].Reason, "占用") || !strings.Contains(rows["offline"].Reason, "离线") || rows["ready"].State != "applying" {
		t.Fatalf("bad split: %+v", rows)
	}
	d, err := active(f.s.db)
	if err != nil || !slices.Equal(d.Job.Nodes, []string{"ix", "ready"}) || len(d.Next.Catalog.EntryGroups[0].Nodes) != 2 {
		t.Fatalf("unexpected job %+v %v", d.Job, err)
	}
	f.report(t, "ix", false)
	options := f.s.options
	if err = f.s.Close(); err != nil {
		t.Fatal(err)
	}
	f.s, err = Open(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.s.Close() })
	f.s.stop()
	f.s.workers.Wait()
	f.admin = testConsole(t, f.s).login(t)
	if err = f.s.memberStep(""); err != nil {
		t.Fatal(err)
	}
	f.report(t, "ready", false)
	if err = f.s.memberStep(""); err != nil {
		t.Fatal(err)
	}
	cur, err := current(f.s.db)
	if err != nil || cur.Revision != 4 || !slices.Equal(cur.Catalog.EntryGroups[0].Nodes, []string{"a", "ready"}) || !slices.Equal(cur.Catalog.Templates[0].Paths[1].Hops, []string{"ix"}) {
		t.Fatalf("lost approved path after restart: %+v %v", cur, err)
	}
	// A normal change can release the conflicting socket. A retry must not
	// re-enable the other service or resubmit the successful sibling.
	// The candidate acknowledged above cannot renew the busy Node's heartbeat.
	st, err := status(f.s.db, "busy")
	if err != nil || !st.Enrolled || st.Online || st.LastSeen == nil {
		t.Fatalf("busy: restart must preserve the last observation but require a fresh heartbeat: %v", err)
	}
	f.report(t, "busy", false)
	cur.Catalog.Services[1].Disabled = true
	j := submit(t, f.s, cur.Catalog, cur.Revision)
	rows = f.call(t, "POST /member-rollouts/"+rows["busy"].ID+"/retry", "{}")
	if rows["busy"].State != "queued" || rows["busy"].Attempts != 0 {
		t.Fatal("ordinary job should defer the retry", rows)
	}
	d, err = active(f.s.db)
	if err != nil || d.Job.ID != j.ID {
		t.Fatal("preempted ordinary job", err, d.Job)
	}
	f.report(t, "busy", false)
	if err = f.s.memberStep(""); err != nil {
		t.Fatal(err)
	}
	rows = f.call(t, "GET /member-rollouts", "")
	if rows["ready"].State != "succeeded" || rows["busy"].State != "applying" {
		t.Fatalf("retry: %+v", rows)
	}
	f.report(t, "busy", false)
	rows = f.call(t, "POST /member-rollouts/"+rows["offline"].ID+"/cancel", "{}")
	if rows["offline"].State != "cancelled" || rows["busy"].State != "succeeded" {
		t.Fatal(rows)
	}
	f.peers["offline"] = join(t, f.s, "offline")
	if err = f.s.memberStep(""); err != nil {
		t.Fatal(err)
	}
	cur, err = current(f.s.db)
	if err != nil || cur.Revision != 6 || !cur.Catalog.Services[1].Disabled || !slices.Equal(cur.Catalog.EntryGroups[0].Nodes, []string{"a", "ready", "busy"}) {
		t.Fatal("unrelated edit lost, cancelled retry or duplicate", err, cur)
	}
}

func TestMemberRolloutFailureAndCompensation(t *testing.T) {
	f := newMemberSite(t)
	rows := f.call(t, "POST /member-rollouts/apply", f.preview(t, `[{"node":"ready"}]`))
	m := rows["ready"]
	f.report(t, "ready", true)
	if err := f.s.memberStep(""); err != nil {
		t.Fatal(err)
	}
	f.admin.call(t, "POST /member-rollouts/"+m.ID+"/retry", "{}", 409)
	f.report(t, "ready", false)
	rows = f.call(t, "GET /member-rollouts", "")
	if rows["ready"].State != "retry" || !strings.Contains(rows["ready"].Reason, "模拟端口占用") || rows["ready"].Next == nil {
		t.Fatal(rows)
	}
	if err := f.s.memberStep(""); err != nil {
		t.Fatal(err)
	}
	q, err := loadMemberQueue(f.s.db)
	if err != nil {
		t.Fatal(err)
	}
	soon := time.Now().UTC().Add(-time.Second)
	q[0].Members[0].Next = &soon
	if err := persist.Save(f.s.db, memberQueueKey, q); err != nil {
		t.Fatal(err)
	}
	if err := f.s.memberStep(""); err != nil {
		t.Fatal(err)
	}
	rows = f.call(t, "GET /member-rollouts", "")
	if rows["ready"].State != "applying" || rows["ready"].Job == m.Job || rows["ready"].Attempts != 2 {
		t.Fatal(rows)
	}
	f.call(t, "POST /member-rollouts/"+m.ID+"/cancel", "{}")
	f.report(t, "ready", false)
	if err := f.s.memberStep(""); err != nil {
		t.Fatal(err)
	}
	if rows = f.call(t, "GET /member-rollouts", ""); rows["ready"].State != "cancelled" {
		t.Fatal(rows)
	}
	cur, err := current(f.s.db)
	if err != nil || cur.Revision != 3 {
		t.Fatal("cancelled candidate committed", err)
	}
}

func TestMemberRolloutStaleAndGuarded(t *testing.T) {
	f := newMemberSite(t)
	g := testConsole(t, f.s)
	g.call(t, "GET /member-rollouts", "", 401)
	data, _ := f.admin.call(t, "POST /keys", `{"scope":"write","name":"test"}`, 200)
	var key struct{ Token string }
	if json.Unmarshal(data, &key) != nil || key.Token == "" {
		t.Fatal("key creation failed")
	}
	g.token = key.Token
	g.call(t, "POST /member-rollouts/preview", "{}", 403)
	f.admin.call(t, "POST /member-rollouts/preview", `{"revision":3,"group":"edge","members":[{"node":"a"}]}`, 422)
	f.admin.call(t, "POST /member-rollouts/preview", `{"revision":3,"group":"edge","members":[{"node":"ready","paths":{"other":{}}}]}`, 422)
	f.admin.call(t, "POST /member-rollouts/preview", `{"revision":3,"group":"edge","members":[{"node":"ready"},{"node":"ready"}]}`, 422)
	rows := f.call(t, "POST /member-rollouts/apply", f.preview(t, `[{"node":"offline","paths":{"primary":{"hops":["ix"]}}}]`))
	cur, err := current(f.s.db)
	if err != nil {
		t.Fatal(err)
	}
	cur.Catalog.Nodes[1].Address = "192.0.2.111"
	submit(t, f.s, cur.Catalog, 3)
	f.peers["offline"] = join(t, f.s, "offline")
	rows = f.call(t, "POST /member-rollouts/"+rows["offline"].ID+"/retry", "{}")
	if rows["offline"].State != "review" || rows["offline"].Job != "" {
		t.Fatal("stale candidate applied", rows)
	}
	f.admin.call(t, "POST /member-rollouts/"+rows["offline"].ID+"/retry", "{}", 409)
	if _, err = f.s.db.Exec(`INSERT INTO commerce_accounts(id,email,password,enabled,invite,created)
		VALUES('buyer','buyer@local.test',X'01',0,'invite',1);
		INSERT INTO commerce_plans VALUES('plan',0,'{}');
		INSERT INTO commerce_subscriptions VALUES('buyer','plan','svc',1)`); err != nil {
		t.Fatal(err)
	}
	data, _ = f.admin.call(t, "POST /member-rollouts/preview", `{"revision":4,"group":"edge","members":[{"node":"ready"}]}`, 409)
	if !strings.Contains(string(data), "订阅") {
		t.Fatal(string(data))
	}
}

func TestMemberRolloutReviewSurvivesLateReconcile(t *testing.T) {
	f := newMemberSite(t)
	ticket := f.preview(t, `[{"node":"ready"},{"node":"busy"},{"node":"offline"}]`)
	testConsole(t, f.s).login(t).call(t, "POST /member-rollouts/apply", ticket, 409)
	rows := f.call(t, "POST /member-rollouts/apply", ticket)
	f.report(t, "ready", false)
	// An administrator updates the template after the ACK but before the
	// queue has copied the successful job's precomputed next binding.
	cur, err := current(f.s.db)
	if err != nil {
		t.Fatal(err)
	}
	cur.Catalog.Templates[0].GroupPath = &spec.Path{Hops: []string{"ix"}}
	submit(t, f.s, cur.Catalog, 4)
	rows = f.call(t, "POST /member-rollouts/"+rows["offline"].ID+"/retry", "{}")
	if rows["ready"].State != "succeeded" || rows["offline"].State != "review" || rows["busy"].State != "review" {
		t.Fatalf("implicit approval of a later admin change: %+v", rows)
	}
	cur, err = current(f.s.db)
	if err != nil || cur.Revision != 5 || !slices.Equal(cur.Catalog.Templates[0].GroupPath.Hops, []string{"ix"}) {
		t.Fatal("admin path changed", cur, err)
	}
}

func TestMemberRolloutDelta(t *testing.T) {
	for _, test := range []struct {
		name                    string
		movePort, relay, shared bool
		conflict                string
	}{
		{name: "fixed old endpoint"},
		{name: "auto port relocation", movePort: true, conflict: "端口"},
		{name: "private relay", relay: true},
		{name: "shared relay ACL", relay: true, shared: true, conflict: "共享中转"},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := spec.Catalog{
				Nodes: []spec.Node{
					{ID: "a", Address: "192.0.2.1", Pool: "20001-20002"},
					{ID: "b", Address: "192.0.2.2", Pool: "20001-20002"},
					{ID: "ix", Address: "192.0.2.3", Pool: "30001"},
					{ID: "other", Address: "192.0.2.4", Pool: "40001"},
				},
				EntryGroups: []spec.EntryGroup{{ID: "edge", Name: "入口", Nodes: []string{"a"}}},
				Templates:   []spec.Template{{ID: "primary", EntryGroup: "edge", GroupPath: &spec.Path{}, Driver: "native", Protocol: "tcp", Allow: []string{"127.0.0.1"}}},
				Services:    []spec.Service{{ID: "svc", TemplateID: "primary", Target: "127.0.0.1:31234"}},
			}
			if test.movePort {
				c.Nodes[1].Pool = "20002"
			}
			if test.relay {
				c.Templates[0].GroupPath.Hops = []string{"ix"}
			}
			if test.shared {
				c.Templates = append(c.Templates, spec.Template{ID: "other", Paths: []spec.Path{{Entry: "other", Hops: []string{"ix"}}}, Driver: "native", Protocol: "tcp", Allow: []string{"127.0.0.1"}})
				c.Services = append(c.Services, spec.Service{ID: "other", TemplateID: "other", Target: "127.0.0.1:31234"})
			}
			old, err := planner.Build(c, spec.Plan{})
			if err != nil {
				t.Fatal(err)
			}
			c.EntryGroups[0].Nodes = append(c.EntryGroups[0].Nodes, "b")
			next, err := planner.Build(c, old)
			if err != nil {
				t.Fatal(err)
			}
			_, err = memberDelta(old, next, map[string]bool{"svc": true}, "b")
			if test.conflict == "" && err != nil || test.conflict != "" && (err == nil || !strings.Contains(err.Error(), test.conflict)) {
				t.Fatal("unexpected scope check", err, next.Changes)
			}
		})
	}
}
