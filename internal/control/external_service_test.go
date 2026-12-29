package control

import (
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	externalDirectory = "GET /external-services"
	externalPreview   = "POST /external-services/preview"
	externalApply     = "POST /external-services/apply"
	externalEnable    = `{"service_id":"line","action":"enable","revision":2}`
)

type externalServiceSite struct {
	*Server
	admin, guest webClient
	peer         *x509.Certificate
	report       spec.Report
}

func newExternalServiceSite(t *testing.T, port int) *externalServiceSite {
	t.Helper()
	s, guest := testFactorServer(t)
	s.stop()
	s.workers.Wait()
	f := &externalServiceSite{Server: s, admin: guest.login(t), guest: guest, peer: join(t, s, "a")}
	cur, err := current(s.db)
	if err != nil {
		t.Fatal(err)
	}
	c := cur.Catalog
	c.Nodes[0].Bind, c.Nodes[0].Pool = "127.0.0.1", fmt.Sprint(port)
	c.Templates = []spec.Template{{ID: "local", Driver: "external", ExternalProfile: "site", Protocol: "tcp", Allow: []string{"127.0.0.1/32"}, Paths: []spec.Path{{Entry: "a"}}}}
	c.Services = []spec.Service{
		{ID: "line", TemplateID: "local", Target: "fixed.example:443", Port: port, Disabled: true},
		{ID: "other", TemplateID: "local", Target: "other.example:443", Disabled: true},
		{ID: "owned", TemplateID: "local", Target: "fixed.example:443", Owner: "tenant", Disabled: true},
	}
	submit(t, s, c, cur.Revision)
	f.report.Status = spec.NodeStatus{ID: "a", Drivers: []string{"external", spec.ExternalServiceFeature, spec.RestartFeature}}
	p := spec.ExternalServiceStatus{Name: "site", Protocol: "tcp", Grant: spec.ExternalServiceGrant("site", "tcp", "fixed.example:443"), Version: identity.Hash("v1"), Health: "tcp_open"}
	f.report.ExternalServices = &spec.ExternalServiceReport{Profiles: []spec.ExternalServiceStatus{p}}
	f.heartbeat(t)
	return f
}

func (f *externalServiceSite) heartbeat(t *testing.T) *spec.Assignment {
	t.Helper()
	reply, err := f.exchange(f.peer, f.report)
	if err != nil || !slices.Contains(reply.Features, spec.ExternalServiceFeature) {
		t.Fatal("heartbeat", err)
	}
	return reply.Target
}

func (f *externalServiceSite) previewLine(t *testing.T, action string) string {
	t.Helper()
	cur, err := current(f.db)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := f.admin.call(t, externalPreview, fmt.Sprintf(`{"service_id":"line","action":%q,"revision":%d}`, action, cur.Revision), 200)
	var p externalServiceImpact
	if err := json.Unmarshal(raw, &p); err != nil || p.Action != action || p.ServiceID != "line" || p.Profile != "site" ||
		p.Ticket == "" || p.Target != "fixed.example:443" || !p.Expires.After(time.Now()) || len(p.Entries) != 1 || p.Entries[0].Node != "a" ||
		!slices.Equal(p.Allow, []string{"127.0.0.1/32"}) || strings.Contains(string(raw), "restart_token") {
		t.Fatal("bad impact", string(raw))
	}
	return fmt.Sprintf(`{"ticket":%q,"confirm":true}`, p.Ticket)
}

func TestExternalServiceAuthority(t *testing.T) {
	f := newExternalServiceSite(t, 20201)
	f.admin.call(t, "POST /staff", `{"username":"alice","password":"alice-login-test","role":"observer","mfa":false}`, 200)
	staff := loginStaff(t, f.guest, staffCredentials)
	raw, _ := f.admin.call(t, "POST /keys", `{"name":"test","scope":"write"}`, 200)
	var key struct{ Token string }
	if json.Unmarshal(raw, &key) != nil || key.Token == "" {
		t.Fatal("no API token")
	}
	writer := f.guest
	writer.token = key.Token
	for _, path := range []string{externalDirectory, externalPreview, externalApply} {
		f.guest.call(t, path, "", 401)
		staff.call(t, path, "", 403)
		writer.call(t, path, "", 403)
	}
	f.admin.call(t, externalPreview, externalEnable, 403, func(r *http.Request) { r.Header.Set("Origin", "https://untrusted.invalid") })
	f.admin.call(t, externalDirectory+"?node=unknown", "", 404)
	raw, _ = f.admin.call(t, externalDirectory+"?node=a", "", 200)
	var d externalServiceDirectory
	if json.Unmarshal(raw, &d) != nil || len(d.Profiles) != 1 || d.Profiles[0].Health != "tcp_open" || len(d.Services) != 3 ||
		!d.Services[0].Matches || d.Services[1].Matches || !d.Services[2].Protected {
		t.Fatal(string(raw))
	}
	p := &f.report.ExternalServices.Profiles[0]
	if strings.Contains(string(raw), p.Grant) || strings.Contains(string(raw), p.Version) || strings.Contains(string(raw), "fixed.example") {
		t.Fatal("leaked manifest", string(raw))
	}
	for _, client := range []webClient{f.admin, writer, staff} {
		out, _ := client.call(t, "GET /state", "", 200)
		for _, s := range []string{"tcp_open", p.Version, p.Grant, "external_services"} {
			if strings.Contains(string(out), s) {
				t.Fatal("diagnostic in state", s)
			}
		}
	}
	for _, field := range []string{"allow", "command", "local", "target", "restart_token", "protocol", "profile", "port"} {
		f.admin.call(t, externalPreview, strings.TrimSuffix(externalEnable, "}")+fmt.Sprintf(`,%q:"injected"}`, field), 400)
	}
	f.admin.call(t, externalPreview, strings.Replace(externalEnable, "enable", "install", 1), 422)
	for _, id := range []string{"owned", "other", "missing"} {
		f.admin.call(t, externalPreview, strings.Replace(externalEnable, "line", id, 1), 409)
	}
	body := f.previewLine(t, "enable")
	f.admin.call(t, externalApply, strings.Replace(body, "true", "false", 1), 422)
	f.guest.login(t).call(t, externalApply, body, 409)
	p.Version = identity.Hash("new-port")
	f.heartbeat(t)
	f.admin.call(t, externalApply, body, 409)
	for _, bad := range []string{"tcp_failed", "conflict", "unknown"} {
		p.Health = bad
		f.heartbeat(t)
		f.admin.call(t, externalPreview, externalEnable, 409)
	}
	p.Health = "unchecked"
	f.heartbeat(t)
	body = f.previewLine(t, "enable")
	if err := persist.Save(f.db, targetPolicyKey, targetPolicy{Version: 1, Targets: []string{"fixed.example:443"}}); err != nil {
		t.Fatal(err)
	}
	f.admin.call(t, externalApply, body, 409)
	dpl, err := active(f.db)
	if err != nil || dpl.Job.ID != "" {
		t.Fatal("unauthorized deployment", err)
	}
}

func TestExternalServiceRejectsStaleReports(t *testing.T) {
	f := newExternalServiceSite(t, 20202)
	p := f.report.ExternalServices.Profiles[0]
	badName, udp, mismatch := p, p, p
	badName.Name = "not/allowed"
	udp.Protocol = "udp"
	mismatch.Protocol = "both"
	for _, report := range []*spec.ExternalServiceReport{
		{}, {Invalid: true}, {Invalid: true, Profiles: []spec.ExternalServiceStatus{p}},
		{Profiles: []spec.ExternalServiceStatus{p, p}}, {Profiles: []spec.ExternalServiceStatus{badName}},
		{Profiles: []spec.ExternalServiceStatus{udp}}, {Profiles: []spec.ExternalServiceStatus{mismatch}},
		{Profiles: make([]spec.ExternalServiceStatus, spec.MaxExternalServices+1)},
	} {
		f.report.ExternalServices = report
		f.heartbeat(t)
		f.admin.call(t, externalPreview, externalEnable, 409)
	}
	f.report.ExternalServices = &spec.ExternalServiceReport{Profiles: []spec.ExternalServiceStatus{p}}
	f.heartbeat(t)
	f.mu.Lock()
	state := f.externalServices["a"]
	state.seen = time.Now().Add(-time.Minute)
	f.externalServices["a"] = state
	f.mu.Unlock()
	f.admin.call(t, externalPreview, externalEnable, 409)
	raw, _ := f.admin.call(t, externalDirectory, "", 200)
	if !strings.Contains(string(raw), `"state":"stale"`) || strings.Contains(string(raw), "tcp_open") {
		t.Fatal(string(raw))
	}
	f.heartbeat(t)
	f.report.Status.ID = "ix"
	if _, err := f.exchange(f.peer, f.report); err == nil {
		t.Fatal("accepted another node identity")
	}
	f.report.Status.ID = "a"
	f.report.Status.Drivers = []string{"external"}
	f.report.ExternalServices = nil
	f.heartbeat(t)
	f.admin.call(t, externalPreview, externalEnable, 409)
}

func TestExternalServiceMultiEntryRollback(t *testing.T) {
	f := newExternalServiceSite(t, 20002)
	peer := join(t, f.Server, "ix")
	cur, err := current(f.db)
	if err != nil {
		t.Fatal(err)
	}
	c := cur.Catalog
	c.Templates[0].Paths = append(c.Templates[0].Paths, spec.Path{Entry: "ix"})
	c.Nodes[1].Bind = "127.0.0.1"
	submit(t, f.Server, c, cur.Revision)
	cmd := strings.Replace(externalEnable, `"revision":2`, `"revision":3`, 1)
	// An authenticated grant for a cannot authorize ix, even if the
	// profile names and the entry ports on both Nodes are identical.
	ix := f.report
	ix.Status.ID = "ix"
	profiles := slices.Clone(ix.ExternalServices.Profiles)
	ix.ExternalServices = &spec.ExternalServiceReport{Profiles: profiles}
	profiles[0].Grant = spec.ExternalServiceGrant("site", "tcp", "fixed.example:444")
	if _, err := f.exchange(peer, ix); err != nil {
		t.Fatal(err)
	}
	f.admin.call(t, externalPreview, cmd, 409)
	profiles[0].Grant = f.report.ExternalServices.Profiles[0].Grant
	if _, err := f.exchange(peer, ix); err != nil {
		t.Fatal(err)
	}
	raw, _ := f.admin.call(t, externalPreview, cmd, 200)
	var preview externalServiceImpact
	if json.Unmarshal(raw, &preview) != nil || len(preview.Entries) != 2 {
		t.Fatal(string(raw))
	}
	raw, _ = f.admin.call(t, externalApply, fmt.Sprintf(`{"ticket":%q,"confirm":true}`, preview.Ticket), 200)
	var job spec.Job
	if json.Unmarshal(raw, &job) != nil || len(job.Nodes) != 2 {
		t.Fatal(string(raw))
	}
	reports := map[string]*spec.Report{"a": &f.report, "ix": &ix}
	certs := map[string]*x509.Certificate{"a": f.peer, "ix": peer}
	step := func(id string) *spec.Assignment {
		t.Helper()
		reply, err := f.exchange(certs[id], *reports[id])
		if err != nil {
			t.Fatal(err)
		}
		return reply.Target
	}
	ack := func(id string, a *spec.Assignment) {
		t.Helper()
		r := reports[id]
		r.Applied, r.Operation, r.Rejected, r.Status.Error = a.Generation, a.Operation, 0, ""
		if step(id) != nil {
			t.Fatal("unexpected target")
		}
	}
	first, second := job.Nodes[0], job.Nodes[1]
	a := step(first)
	if a == nil || len(a.Listeners) != 1 {
		t.Fatal(a)
	}
	ack(first, a)
	b := step(second)
	if b == nil || len(b.Listeners) != 1 {
		t.Fatal(b)
	}
	reports[second].Rejected = b.Generation
	reports[second].Status.Error = "本机授权已变化"
	compensate := step(second)
	if compensate == nil || len(compensate.Listeners) != 0 || compensate.Generation <= b.Generation {
		t.Fatal(compensate)
	}
	ack(second, compensate)
	compensate = step(first)
	if compensate == nil || len(compensate.Listeners) != 0 {
		t.Fatal(compensate)
	}
	ack(first, compensate)
	cur, err = current(f.db)
	if err != nil || cur.Revision != 3 || !cur.Catalog.Services[0].Disabled {
		t.Fatalf("rollback failed %+v %v", cur, err)
	}
	out, _ := f.admin.call(t, "GET /jobs/"+job.ID, "", 200)
	if !strings.Contains(string(out), `"status":"failed"`) {
		t.Fatal(string(out))
	}
}
