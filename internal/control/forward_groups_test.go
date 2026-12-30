package control

import (
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func groupFixture(t *testing.T) (*memberSite, forwardingGroup) {
	t.Helper()
	s, c := fixture(t)
	s.stop()
	s.workers.Wait()
	f := &memberSite{s: s, admin: testConsole(t, s).login(t), peers: map[string]*x509.Certificate{}}
	c.Nodes[0].Pool = "13000-13005"
	c.Nodes = append(c.Nodes,
		spec.Node{ID: "mid", Address: "10.1.0.3", Pool: "31000-31005", NAT: []spec.PortMap{{Port: 31000, External: 32000}}},
		spec.Node{ID: "x", Address: "10.1.0.4", Pool: "35001-35005"},
		spec.Node{ID: "z", Address: "10.1.0.5", Pool: "36001-36005"})
	c.Templates = []spec.Template{
		{ID: "front", Driver: "native", Protocol: "tcp", Allow: []string{"192.0.2.0/24"}, Meter: true, Paths: []spec.Path{{Entry: "a"}}},
		{ID: "tunnel", Driver: "gost", Protocol: "tcp", Allow: []string{"192.0.2.0/24"}, Paths: []spec.Path{{Entry: "mid", Hops: []string{"x"}}}},
	}
	submit(t, s, c, 1)
	for _, n := range c.Nodes {
		f.peers[n.ID] = join(t, s, n.ID)
	}
	return f, forwardingGroup{ID: "groupA", Name: "工作组", Protocol: "tcp", Front: "front", Selected: "main", Members: []forwardMember{
		{ID: "main", Name: "主路径", Stages: []forwardStage{{Node: "mid", Template: "tunnel"}, {Node: "z"}}},
		{ID: "spare", Name: "备用主机", Stages: []forwardStage{{Node: "ix"}}},
	}, Rules: []forwardRule{{ID: "service", Name: "业务", Port: 13000, Target: "service.test:9000", Up: 10}, {ID: "more", Name: "第二个端口", Target: "service.test:9001"}}, Automatic: true, FailSeconds: 20, RecoverSeconds: 30}
}

func groupPreview(t *testing.T, f *memberSite, action string, g forwardingGroup, want int) forwardPreview {
	t.Helper()
	b, e := readForwardBook(f.s.db)
	settlementCheck(t, e)
	cur, e := current(f.s.db)
	settlementCheck(t, e)
	in := forwardInput{cur.Revision, b.Version, action, g}
	body, _ := json.Marshal(in)
	if want == 200 {
		p, e := f.s.forwardOperationForTest(in)
		if e != nil {
			t.Fatal("preview:", e)
		}
		if len(p.Next.Catalog.Nodes) == 0 {
			t.Fatal("no plan")
		}
	}
	raw, _ := f.admin.call(t, "POST /forward-groups/preview", string(body), want)
	var p forwardPreview
	if want == 200 {
		settlementCheck(t, json.Unmarshal(raw, &p))
		if p.Ticket == "" {
			t.Fatal("no preview ticket")
		}
	}
	return p
}
func (s *Server) forwardOperationForTest(in forwardInput) (forwardPreview, error) {
	var p forwardPreview
	e := s.db.Update(func(tx *sql.Tx) error {
		c, e := current(tx)
		if e != nil {
			return e
		}
		b, e := readForwardBook(tx)
		if e != nil {
			return e
		}
		p, e = buildForwardPreview(tx, c, b, in)
		return e
	})
	return p, e
}
func groupApply(t *testing.T, f *memberSite, p forwardPreview) {
	t.Helper()
	cmd := fmt.Sprintf(`{"ticket":%q}`, p.Ticket)
	f.admin.call(t, "POST /forward-groups/apply", cmd, 200)
	f.admin.call(t, "POST /forward-groups/apply", cmd, 409)
}
func groupSettle(t *testing.T, f *memberSite, reject bool) {
	t.Helper()
	for range 36 {
		d, e := active(f.s.db)
		settlementCheck(t, e)
		if d.Job.ID == "" {
			return
		}
		id := d.Job.Nodes[d.Job.Completed]
		a, e := read[spec.Assignment](f.s.db, "SELECT body FROM assignments WHERE id=?", id)
		settlementCheck(t, e)
		r := spec.Report{Status: spec.NodeStatus{ID: id, Drivers: []string{"native", "gost-relay"}, Revision: a.Revision, Resources: &spec.Resources{SampledAt: time.Now(), AppliedGeneration: a.Generation}}, Applied: a.Generation, Operation: a.Operation}
		if reject {
			r.Applied = 0
			r.Rejected = a.Generation
			r.Status.Error = "simulated rejection"
			reject = false
		}
		_, e = f.s.exchange(f.peers[id], r)
		settlementCheck(t, e)
	}
	t.Fatal("did not complete")
}

func TestForwardGroupLifecycle(t *testing.T) {
	f, g := groupFixture(t)
	guest := testConsole(t, f.s)
	guest.call(t, "GET /forward-groups", "", 401)
	k, _ := f.admin.call(t, "POST /keys", `{"scope":"write","name":"operations"}`, 200)
	var key struct{ Token string }
	settlementCheck(t, json.Unmarshal(k, &key))
	guest.token = key.Token
	guest.call(t, "POST /forward-groups/preview", "{}", 403)
	p := groupPreview(t, f, "create", g, 200)
	if len(p.Public) != 2 || len(p.State.Traces) != 4 {
		t.Fatalf("incorrect children %d/%d", len(p.Public), len(p.State.Traces))
	}
	other := testConsole(t, f.s).login(t)
	other.call(t, "POST /forward-groups/apply", fmt.Sprintf(`{"ticket":%q}`, p.Ticket), 409)
	groupApply(t, f, p)
	b, e := readForwardBook(f.s.db)
	settlementCheck(t, e)
	if len(b.Groups) > 0 {
		t.Fatal("activated before delivery")
	}
	groupSettle(t, f, false)
	b, e = readForwardBook(f.s.db)
	settlementCheck(t, e)
	if b.Version != 1 || len(b.Groups) != 1 {
		t.Fatal("missing group", b)
	}
	first, e := current(f.s.db)
	settlementCheck(t, e)
	if len(first.Catalog.Services) != 8 {
		t.Fatal("bad service count", len(first.Catalog.Services))
	}
	byID := func(cur snapshot, id string) spec.Service {
		for _, s := range cur.Catalog.Services {
			if s.ID == id {
				return s
			}
		}
		t.Fatal(id)
		return spec.Service{}
	}
	front := byID(first, g.service("service", "", 0))
	if !strings.HasPrefix(front.Target, "10.1.0.3:") || front.Port != 13000 {
		t.Fatal(front)
	}
	var translated bool
	for _, l := range first.Plan.Listeners {
		if l.NodeID == "mid" && !slices.Equal(l.Allow, []string{"10.1.0.1/32"}) || l.NodeID == "z" && !slices.Equal(l.Allow, []string{"10.1.0.4/32"}) {
			t.Fatal("upstream not exact", l)
		}
		if l.NodeID == "a" && l.Target == "10.1.0.3:32000" {
			translated = true
		}
	}
	if !translated {
		t.Fatal("missing NAT mapping")
	}
	changed := first.Catalog
	changed.Services = slices.Clone(changed.Services)
	changed.Services[0].Target = "other.test:80"
	if _, e := f.s.preview("admin", first.Revision, changed, nil); e == nil {
		t.Fatal("direct edit permitted")
	}
	for _, reject := range []bool{true, false} {
		g.Selected = "spare"
		p = groupPreview(t, f, "switch", g, 200)
		if !slices.Equal(p.Nodes, []string{"a"}) {
			t.Fatal("unnecessary updates", p.Nodes)
		}
		groupApply(t, f, p)
		groupSettle(t, f, reject)
		b, e = readForwardBook(f.s.db)
		settlementCheck(t, e)
		if b.Events[0].Success == reject || (b.Groups[g.ID].Group.Selected == "main") != reject {
			t.Fatalf("incorrect selection %+v", b.Events)
		}
	}
	now, e := current(f.s.db)
	settlementCheck(t, e)
	v := byID(now, front.ID)
	if !strings.HasPrefix(v.Target, "10.1.0.2:") || v.Port != front.Port {
		t.Fatal(v)
	}
	for _, action := range []string{"pause", "resume", "delete"} {
		p = groupPreview(t, f, action, g, 200)
		groupApply(t, f, p)
		groupSettle(t, f, false)
	}
	b, e = readForwardBook(f.s.db)
	settlementCheck(t, e)
	last, e := current(f.s.db)
	settlementCheck(t, e)
	if len(b.Groups) != 0 || len(last.Catalog.Services) != 0 || len(last.Catalog.Templates) != 2 || len(last.Plan.Listeners) != 0 {
		t.Fatal("incomplete cleanup")
	}
}
func TestForwardGroupWindows(t *testing.T) {
	g := forwardingGroup{Automatic: true, FailSeconds: 30, RecoverSeconds: 30, Selected: "a"}
	s := forwardState{Group: g, Updated: 100, Samples: []groupSignal{{Member: "a", Since: 100}, {Member: "b", OK: true, Since: 110}}}
	if forwardChoice(s, 139) != "" || forwardChoice(s, 140) != "b" {
		t.Fatal("windows ignored")
	}
	s.Group.Selected = "b"
	s.Samples[0].OK = true
	if forwardChoice(s, 200) != "" {
		t.Fatal("implicit failback")
	}
	s.Group.Failback = true
	if forwardChoice(s, 200) != "a" {
		t.Fatal("no failback")
	}
	s.Group.Automatic = false
	if forwardChoice(s, 200) != "" {
		t.Fatal("fixed member changed")
	}
}
func TestForwardGroupRejectsCycle(t *testing.T) {
	f, g := groupFixture(t)
	g.Members[1].Stages[0].Node = "a"
	groupPreview(t, f, "create", g, 422)
	g.Members[1].Stages[0].Node = "z"
	g.Members[1].Stages[0].Template = "tunnel"
	groupPreview(t, f, "create", g, 422)
}

// Automatic selection must wait for both sustained failure and a fresh
// successful receipt. An unrelated Node must never be included in the job.
func TestForwardGroupAutomaticReceipt(t *testing.T) {
	f, g := groupFixture(t)
	p := groupPreview(t, f, "create", g, 200)
	if p.Nodes[len(p.Nodes)-1] != "a" || slices.Index(p.Nodes, "z") > slices.Index(p.Nodes, "mid") {
		t.Fatal("wrong ordering", p.Nodes)
	}
	groupApply(t, f, p)
	groupSettle(t, f, false)
	send := func(issue string) {
		a, e := read[spec.Assignment](f.s.db, "SELECT body FROM assignments WHERE id=?", "mid")
		settlementCheck(t, e)
		_, e = f.s.exchange(f.peers["mid"], spec.Report{Status: spec.NodeStatus{ID: "mid", Drivers: []string{"native", "gost-relay"}, Revision: a.Revision, Error: issue, Resources: &spec.Resources{SampledAt: time.Now(), AppliedGeneration: a.Generation}}, Applied: a.Generation, Operation: a.Operation})
		settlementCheck(t, e)
	}
	send("维护")
	now := time.Now()
	for i := range 4 {
		settlementCheck(t, f.s.monitorForward(now.Add(time.Duration(10*i)*time.Second)))
		d, e := active(f.s.db)
		settlementCheck(t, e)
		if i < 3 && d.Job.ID != "" {
			t.Fatal("premature change")
		}
		if i == 3 && (!slices.Equal(d.Job.Nodes, []string{"a"}) || d.Job.Actor != g.owner()) {
			t.Fatal(d.Job)
		}
	}
	groupSettle(t, f, false)
	send("")
	for i := range 6 {
		settlementCheck(t, f.s.monitorForward(now.Add(time.Duration(40+10*i)*time.Second)))
	}
	b, e := readForwardBook(f.s.db)
	settlementCheck(t, e)
	if b.Groups[g.ID].Group.Selected != "spare" || len(b.Events) != 2 || b.Events[0].Action != "auto" {
		t.Fatal(b.Events)
	}
	d, e := active(f.s.db)
	settlementCheck(t, e)
	if d.Job.ID != "" {
		t.Fatal("unrequested failback")
	}
}
