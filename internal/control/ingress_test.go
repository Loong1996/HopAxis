package control

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/geodata"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestIngressPermissionsPreviewAndLease(t *testing.T) {
	testIngressPermissionsPreviewAndLease(t, false)
}
func TestIngressManagedDriverAndAccessGroup(t *testing.T) {
	testIngressPermissionsPreviewAndLease(t, true)
}
func testIngressPermissionsPreviewAndLease(t *testing.T, managed bool) {
	s, c := fixture(t)
	edge := join(t, s, "a")
	web := testConsole(t, s)
	admin := web.login(t)
	second := web.login(t)
	call := func(w webClient, path string, req any, want int, dst any) {
		t.Helper()
		raw, e := json.Marshal(req)
		if e != nil {
			t.Fatal(e)
		}
		res, _ := w.call(t, "POST /plugins/"+path, string(raw), want)
		if dst != nil {
			if e = json.Unmarshal(res, dst); e != nil {
				t.Fatal(e)
			}
		}
	}
	var pkg plugins.Package
	for _, p := range plugins.Market() {
		if m, e := p.Verify(); e == nil && m.ID == ingressPlugin {
			pkg = p
		}
	}
	target := pluginTarget{ID: ingressPlugin, Source: pkg.Source, SHA256: pkg.SHA256}
	call(admin, "sources", pkg, 200, nil)
	call(admin, "manage", pluginChange{ID: target.ID, Source: target.Source, SHA256: target.SHA256, Operation: "install"}, 200, nil)
	call(web, "ingress/status", target, 401, nil)
	var dashboard ingressDashboard
	load := func(node bool) ingressRow {
		t.Helper()
		dashboard = ingressDashboard{}
		call(admin, "ingress/status", target, 200, &dashboard)
		if node {
			if len(dashboard.Nodes) != 1 {
				t.Fatal(dashboard)
			}
			return dashboard.Nodes[0]
		}
		if len(dashboard.Nodes) != 0 {
			t.Fatal("untrusted host exposed")
		}
		return ingressRow{}
	}
	load(false)
	report := spec.Report{Status: spec.NodeStatus{ID: "a", Version: "test", Drivers: []string{"native", spec.RestartFeature, spec.PluginFeature}}}
	exchange := func() spec.Reply {
		t.Helper()
		reply, e := s.exchange(edge, report)
		if e != nil {
			t.Fatal(e)
		}
		return reply
	}
	if reply := exchange(); reply.Ingress != nil || slices.Contains(reply.Features, spec.IngressFeature) {
		t.Fatal("legacy protocol extension")
	}
	report.Status.Drivers = append(report.Status.Drivers, spec.IngressFeature, spec.IngressNFT)
	if managed {
		report.Status.Drivers = append(report.Status.Drivers, "realm", spec.IngressManaged, spec.AccessFeature)
	}
	if !slices.Contains(exchange().Features, spec.IngressFeature) {
		t.Fatal("missing negotiation")
	}
	c.Templates = []spec.Template{{ID: "tpl", Driver: "native", Protocol: "both", Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "a"}}}}
	c.Services = []spec.Service{{ID: "line", Name: "managed", TemplateID: "tpl", Target: "127.0.0.1:24440", Port: 24441}}
	if managed {
		c.Templates[0].Driver = "realm"
		c.Templates[0].Allow = nil
		c.Templates[0].AccessGroup = "office"
		c.AccessGroups = []spec.AccessGroup{{ID: "office", Name: "值班来源", Default: "deny", Rules: []spec.AccessRule{{Action: "allow", Sources: []string{"192.0.2.1"}}}}}
	}
	submit(t, s, c, 1)
	assigned := exchange().Target
	if assigned == nil {
		t.Fatal("no assignment")
	}
	report.Applied, report.Operation, report.Status.Revision = assigned.Generation, assigned.Operation, assigned.Revision
	exchange()
	var trust pluginPermissions
	call(admin, "permissions", target, 200, &trust)
	grant := func(allow bool) {
		t.Helper()
		scope := pluginBinding{target, pluginScope{Node: "a", Action: plugins.IngressPolicy}, trust.Revision}
		call(admin, "permissions/change", pluginConsent{scope, &allow, true}, 200, nil)
		call(admin, "permissions", target, 200, &trust)
	}
	grant(true)
	row := load(true)
	if len(row.Choices) != 2 {
		t.Fatal("expected explicit TCP and UDP options", row)
	}
	rule := row.Choices[0]
	if managed && (rule.Driver != "realm" || row.Access[rule.Listener] != "office" || len(assigned.AccessGroups) != 1) {
		t.Fatal("lost access group or driver", row)
	}
	rule.Mode = "filter"
	p := spec.IngressPolicy{Backend: "nft", Digest: geodata.BuiltinDigest, Add: []string{"192.0.2.1/32"}, Rules: []spec.IngressRule{rule}}
	preview := func(host string, p spec.IngressPolicy, want int) pluginRun {
		t.Helper()
		batch := ingressBatch{target, trust.Revision, []ingressRequest{{Node: host, Revision: row.Revision, Operation: "set", Policy: &p}}}
		var review ingressReview
		var dst any
		if want == 200 {
			dst = &review
		}
		call(admin, "ingress/preview", batch, want, dst)
		if want == 200 && (len(review.Changes) != 1 || review.Changes[0].IPv4 != 1) {
			t.Fatal(review)
		}
		return pluginRun{Review: review.Review, Confirm: true}
	}
	preview("ix", p, 403)
	if managed {
		p.Rules[0].Driver = "native"
		preview("a", p, 422)
		p.Rules[0] = rule
		if ingressCompatible([]string{spec.IngressFeature}, &p) {
			t.Fatal("accepted legacy agent")
		}
	}
	p.Rules[0].Port = 22
	preview("a", p, 422)
	p.Rules[0] = rule
	p.Digest = "untrusted"
	preview("a", p, 422)
	p.Digest = geodata.BuiltinDigest
	approval := preview("a", p, 200)
	call(second, "ingress/apply", approval, 409, nil)
	grant(false)
	call(admin, "ingress/apply", approval, 409, nil)
	grant(true)
	approval = preview("a", p, 200)
	call(admin, "ingress/apply", approval, 200, nil)
	call(admin, "ingress/apply", approval, 409, nil)
	cmd := exchange().Ingress
	if cmd == nil || cmd.Policy == nil || cmd.Lease {
		t.Fatal("missing initial deployment")
	}
	if repeat := exchange().Ingress; repeat == nil || repeat.ID != cmd.ID {
		t.Fatal("command changed before acknowledgement")
	}
	report.Ingress = &spec.IngressReceipt{ID: cmd.ID, Active: cmd.ID}
	if renew := exchange().Ingress; renew == nil || renew.Policy != nil || !renew.Lease || renew.ID != cmd.ID {
		t.Fatal("invalid lease", renew)
	}
	row = load(true)
	if row.Active == nil || row.Pending {
		t.Fatal(row)
	}
	approval = preview("a", p, 200)
	call(admin, "ingress/apply", approval, 200, nil)
	update := exchange().Ingress
	report.Ingress = &spec.IngressReceipt{ID: update.ID, Active: cmd.ID, Error: "partial failure"}
	if reply := exchange().Ingress; reply == nil || reply.ID != cmd.ID || !reply.Lease {
		t.Fatal("previous policy not renewed on failed update")
	}
	if row = load(true); row.Error == "" || row.Active == nil {
		t.Fatal(row)
	}
	grant(false)
	load(false)
	clear := exchange().Ingress
	if clear == nil || clear.Policy != nil || clear.Lease {
		t.Fatal("withdrawal missing")
	}
	report.Ingress = &spec.IngressReceipt{ID: clear.ID}
	if exchange().Ingress != nil {
		t.Fatal("unexpected work after clear")
	}
	if warnings, e := ingressRollbackWarnings(s.db); e != nil || len(warnings) != 0 {
		t.Fatal(warnings, e)
	}
}
