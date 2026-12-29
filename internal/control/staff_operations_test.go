package control

import (
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	opPreview = "POST /staff/me/operations/preview"
	opApply   = "POST /staff/me/operations/apply"
	opGrant   = `"role":"operator","revision":2,"operations":[{"service_id":"edge","actions":["start","stop","restart"]},{"service_id":"conflict","actions":["start"]}]`
	opCreate  = `{"username":"alice","password":"alice-login-test","mfa":false,` + opGrant + `}`
	opStart   = `{"username":"alice","version":1,"revision":2,"service_id":"edge","action":"start"}`
)

type staffSite struct {
	*Server
	admin, guest webClient
	peer         *x509.Certificate
	report       spec.Report
}

func newStaffSite(t *testing.T) *staffSite {
	t.Helper()
	s, guest := testFactorServer(t)
	f := &staffSite{Server: s, admin: guest.login(t), guest: guest, peer: join(t, s, "a")}
	f.report.Status = spec.NodeStatus{ID: "a", Drivers: []string{"native", "limits-v1", spec.RestartFeature}}
	cur, err := current(s.db)
	if err != nil {
		t.Fatal(err)
	}
	c := cur.Catalog
	c.Nodes[0].Pool = "22001-22010"
	c.Templates = []spec.Template{{ID: "direct", Driver: "native", Protocol: "tcp", Allow: []string{"0.0.0.0/0"}, Paths: []spec.Path{{Entry: "a"}}}}
	for _, id := range []string{"edge", "other", "conflict", "cs-old", "ss-old", "metered-old", "managed"} {
		c.Services = append(c.Services, spec.Service{ID: id, Name: id, Disabled: id != "other", TemplateID: "direct", Target: "private.test:443"})
	}
	c.Services[0].Port = 22002
	c.Services[0].Limits = &spec.ServiceLimits{MaxIPs: 2, QuotaBytes: 1 << 20}
	c.Services[2].Port = 22001 // starting this one would move "other"
	c.Services[6].Owner = "metered-test"
	submit(t, s, c, cur.Revision)
	f.ack(t)
	return f
}

func (f *staffSite) ack(t *testing.T) {
	t.Helper()
	reply, err := f.exchange(f.peer, f.report)
	if err != nil || reply.Target == nil {
		t.Fatal("missing assignment", err)
	}
	f.report.Applied, f.report.Operation = reply.Target.Generation, reply.Target.Operation
	if _, err := f.exchange(f.peer, f.report); err != nil {
		t.Fatal(err)
	}
}

func staffConfirmBody(t *testing.T, c webClient, command string) string {
	t.Helper()
	raw, _ := c.call(t, opPreview, command, 200)
	var p staffImpact
	if json.Unmarshal(raw, &p) != nil || p.Ticket == "" || p.Nodes != 1 || p.Entries != 1 || !p.Public || p.ServiceID != "edge" || !p.Expires.After(time.Now()) || strings.Contains(string(raw), "private.test") {
		t.Fatal("unexpected preview")
	}
	return fmt.Sprintf(`{"ticket":%q}`, p.Ticket)
}

func TestStaffOperationLifecycle(t *testing.T) {
	f := newStaffSite(t)
	f.admin.call(t, "POST /staff", opCreate, 200)
	alice := loginStaff(t, f.guest, staffCredentials)
	sibling := loginStaff(t, f.guest, staffCredentials)
	for _, path := range []string{"GET /staff/services", "GET /staff", "GET /jobs/id", "POST /plans", "POST /plans/id/apply", "POST /history/2/preview", "POST /jobs/id/cancel", "GET /services/edge/endpoints", "POST /staff/alice/grant", "POST /maintenance", "GET /audit"} {
		alice.call(t, path, "", 403)
	}
	f.admin.call(t, opPreview, opStart, 403)
	alice.call(t, opPreview, strings.TrimSuffix(opStart, "}")+`,"catalog":{}}`, 400)
	alice.call(t, opPreview, opStart, 403, func(r *http.Request) { r.Header.Set("Origin", "https://untrusted.test") })
	alice.call(t, opPreview, opStart, 415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	for _, bad := range []string{
		strings.Replace(opStart, "edge", "other", 1), strings.Replace(opStart, "edge", "ss-old", 1),
		strings.Replace(opStart, "start", "delete", 1), strings.Replace(opStart, "alice", "bob", 1),
		strings.Replace(strings.Replace(opStart, "edge", "conflict", 1), "start", "stop", 1),
	} {
		alice.call(t, opPreview, bad, 403)
	}
	alice.call(t, opPreview, strings.Replace(opStart, "edge", "conflict", 1), 409)
	before, err := current(f.db)
	if err != nil || before.Plan.Routes[0].Port != 22001 {
		t.Fatal("fixture", err)
	}
	for i, action := range []string{"start", "restart", "stop"} {
		command := fmt.Sprintf(`{"username":"alice","version":1,"revision":%d,"service_id":"edge","action":%q}`, 2+i, action)
		one := staffConfirmBody(t, alice, command)
		body := staffConfirmBody(t, alice, command)
		alice.call(t, opApply, one, 409)
		sibling.call(t, opApply, body, 409)
		alice.call(t, opApply, strings.TrimSuffix(body, "}")+`,"action":"stop"}`, 400)
		if d, err := active(f.db); err != nil || d.Job.ID != "" {
			t.Fatal("changed without confirmation", err)
		}
		if action == "restart" {
			// The Node can change capabilities while the dialog is open.
			legacy := f.report
			legacy.Status.Drivers = []string{"native", "limits-v1"}
			if _, err := f.exchange(f.peer, legacy); err != nil {
				t.Fatal(err)
			}
			alice.call(t, opApply, body, 409)
			if _, err := f.exchange(f.peer, f.report); err != nil {
				t.Fatal(err)
			}
		}
		raw, _ := alice.call(t, opApply, body, 200)
		alice.call(t, opApply, body, 409)
		alice.call(t, opPreview, command, 409)
		var job staffJobStatus
		if json.Unmarshal(raw, &job) != nil || job.ID == "" || job.Status != "pending" || strings.Contains(string(raw), "private.test") {
			t.Fatal("invalid result")
		}
		d, err := active(f.db)
		if err != nil || d.Job.Actor != "staff:alice" || d.Job.ID != job.ID {
			t.Fatal("incorrect job actor", err)
		}
		f.ack(t)
		cur, err := current(f.db)
		if err != nil || cur.Revision != int64(3+i) || !reflect.DeepEqual(staffOtherPlan(cur.Plan, "edge"), staffOtherPlan(before.Plan, "edge")) {
			t.Fatal("unexpected change", err)
		}
		want := before.Catalog
		want.Services[0].Disabled = action == "stop"
		if action == "restart" {
			token := cur.Catalog.Services[0].RestartToken
			if token == "" {
				t.Fatal("no restart token")
			}
			want.Services[0].RestartToken = token
		}
		if !reflect.DeepEqual(cur.Catalog, want) {
			t.Fatal("operation altered catalog or limits")
		}
		raw, _ = alice.call(t, "GET /state", "", 200)
		var st struct {
			spec.State
			Operator staffOverview
		}
		if json.Unmarshal(raw, &st) != nil || len(st.Catalog.Services)+len(st.Jobs)+len(st.Nodes)+len(st.Plan.Listeners) != 0 ||
			len(st.Operator.Services) != 2 || st.Operator.Latest == nil || st.Operator.Latest.Status != "succeeded" || strings.Contains(string(raw), "other") || strings.Contains(string(raw), "private.test") {
			t.Fatal("operator state exceeded scope")
		}
	}
	audit, _ := f.admin.call(t, "GET /audit", "", 200)
	for _, part := range []string{"staff_start", "staff_restart", "staff_stop", "staff:alice", "service=edge", "ip=127.0.0.1", "staff_denied"} {
		if !strings.Contains(string(audit), part) {
			t.Fatal("missing operation audit", part)
		}
	}
}

func TestStaffGrantAndOperationRevocation(t *testing.T) {
	f := newStaffSite(t)
	f.admin.call(t, "POST /staff", `{"username":"alice","password":"alice-login-test","role":"observer","mfa":false}`, 200)
	viewer := loginStaff(t, f.guest, staffCredentials)
	viewer.call(t, opPreview, opStart, 403)
	viewer.call(t, opApply, "{}", 403)
	grant := `{"version":1,"role":"operator","revision":2,"operations":[%s]}`
	for _, ops := range []string{
		"", `{"service_id":"*","actions":["start"]}`, `{"service_id":"not-found","actions":["start"]}`,
		`{"service_id":"edge","actions":[]}`, `{"service_id":"edge","actions":["delete"]}`,
		`{"service_id":"edge","actions":["start","start"]}`,
		`{"service_id":"edge","actions":["start"]},{"service_id":"edge","actions":["stop"]}`,
		`{"service_id":"cs-old","actions":["start"]}`, `{"service_id":"ss-old","actions":["start"]}`,
		`{"service_id":"metered-old","actions":["start"]}`, `{"service_id":"managed","actions":["start"]}`,
	} {
		f.admin.call(t, "POST /staff/alice/grant", fmt.Sprintf(grant, ops), 422)
	}
	raw, _ := f.admin.call(t, "GET /staff/services?username=alice", "", 200)
	for _, v := range []string{"managed", "ss-old", "cs-old", "metered-old", "private.test"} {
		if strings.Contains(string(raw), v) {
			t.Fatal("ineligible service in choices", v)
		}
	}
	body := `{"version":1,` + opGrant + `}`
	f.admin.call(t, "POST /staff/alice/grant", strings.Replace(body, `"revision":2`, `"revision":1`, 1), 409)
	f.admin.call(t, "POST /staff/alice/grant", strings.Replace(body, "operator", "custom", 1), 422)
	f.admin.call(t, "POST /staff/alice/grant", body, 200)
	viewer.call(t, "GET /state", "", 401)
	c := loginStaff(t, f.guest, staffCredentials)
	cmd := strings.Replace(opStart, `"version":1`, `"version":2`, 1)
	confirm := staffConfirmBody(t, c, cmd)
	// Capture the authenticated principal before revoke. Even if middleware
	// has already accepted this request, a stale writer must be rejected.
	req := httptest.NewRequest("POST", "https://localhost/api/v2/staff/me/operations/apply", strings.NewReader(confirm))
	req.AddCookie(c.cookie)
	p, ok := f.authenticate(req)
	if !ok {
		t.Fatal("login lost")
	}
	f.admin.call(t, "POST /staff/alice/revoke", `{"version":2}`, 200)
	_, err := f.staffOperation(withPrincipal(req, p), true)
	var denied *fail
	if !errors.As(err, &denied) || denied.code != 401 {
		t.Fatal("revoked in-flight request", err)
	}
	c.call(t, opApply, confirm, 401)
	c = loginStaff(t, f.guest, staffCredentials)
	c.call(t, opApply, confirm, 409)
	cmd = strings.Replace(cmd, `"version":2`, `"version":3`, 1)
	confirm = staffConfirmBody(t, c, cmd)
	var expired staffTicket
	if err := persist.Load(f.db, staffTicketKey+"alice", &expired); err != nil {
		t.Fatal(err)
	}
	expired.Expires = time.Now().Add(-time.Minute)
	if err := persist.Save(f.db, staffTicketKey+"alice", expired); err != nil {
		t.Fatal(err)
	}
	c.call(t, opApply, confirm, 409)
	confirm = staffConfirmBody(t, c, cmd)
	// A billing reservation can also exist ahead of the owner change. Roll
	// this simulated reservation back before allowing background workers in.
	rollback := errors.New("rollback reservation fixture")
	err = f.db.Update(func(tx *sql.Tx) error {
		if err := persist.Save(tx, meteredKey, []meteredGrant{{Service: "edge", State: "opening"}}); err != nil {
			return err
		}
		var pending staffTicket
		if err := persist.Load(tx, staffTicketKey+"alice", &pending); err != nil {
			return err
		}
		cur, err := current(tx)
		if err != nil {
			return err
		}
		users, err := readStaff(tx)
		if err != nil {
			return err
		}
		_, _, err = pending.plan(tx, users["alice"], cur)
		if !errors.As(err, &denied) || denied.code != 403 {
			return errors.New("metered reservation not protected")
		}
		return rollback
	})
	if err != rollback {
		t.Fatal(err)
	}
	cur, err := current(f.db)
	if err != nil {
		t.Fatal(err)
	}
	cur.Catalog.Services[0].Target = "replaced.test:443"
	submit(t, f.Server, cur.Catalog, 2)
	c.call(t, opApply, confirm, 409)
	c.call(t, opPreview, strings.Replace(cmd, `"revision":2`, `"revision":3`, 1), 403)
	raw, _ = f.admin.call(t, "GET /staff/services?username=alice", "", 200)
	var choices struct{ Services []staffService }
	if json.Unmarshal(raw, &choices) != nil || choices.Services[0].Actions != nil {
		t.Fatal("stale binding pre-selected")
	}
	f.admin.call(t, "POST /staff/alice/disable", `{"version":3}`, 200)
	c.call(t, opApply, confirm, 401)
	if d, err := active(f.db); err != nil || d.Job.ID != "" {
		t.Fatal("unauthorized job", err)
	}
}

func TestStaffSharedTransitIsolation(t *testing.T) {
	c := spec.Catalog{
		Nodes:     []spec.Node{{ID: "a", Address: "10.1.0.1"}, {ID: "ix", Address: "10.1.0.2", Pool: "20001-20004"}},
		Templates: []spec.Template{{ID: "shared", Driver: "gost", Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}, Allow: []string{"192.0.2.1"}, Protocol: "tcp"}},
		Services: []spec.Service{
			{ID: "other", TemplateID: "shared", Port: 12001, Target: "one.test:443"},
			{ID: "edge", TemplateID: "shared", Port: 12002, Target: "two.test:443"},
		},
	}
	before, err := planner.Build(c, spec.Plan{})
	if err != nil {
		t.Fatal(err)
	}
	c.Services[1].Disabled = true
	after, err := planner.Build(c, before)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before.Routes[1], after.Routes[0]) || reflect.DeepEqual(staffOtherPlan(before, "edge"), staffOtherPlan(after, "edge")) {
		t.Fatal("shared relay allowlist change was not isolated")
	}
}
