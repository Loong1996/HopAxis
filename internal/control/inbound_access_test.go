package control

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestInboundAccessLiveListenerAndIncidentSeparation(t *testing.T) {
	f := diagnosticFixture(t, "both", false)
	s := f.s
	site := testConsole(t, s)
	admin := site.login(t)
	const url = "GET /inbound-access?node=ix&revision=2"
	site.call(t, url, "", 401)
	admin.call(t, "GET /inbound-access?node=ix&revision=1", "", 409)
	admin.call(t, "GET /inbound-access?node=ix&service=diag&revision=2", "", 400)
	admin.call(t, "GET /inbound-access?node=missing&revision=2", "", 404)
	admin.call(t, "GET /inbound-access?service=missing&revision=2", "", 404)
	data, _ := admin.call(t, url, "", 200)
	a := f.data["ix"]
	if strings.Contains(string(data), a.Operation) || strings.Contains(string(data), "127.0.0.1:7001") {
		t.Fatal("assignment details leaked")
	}
	var view inboundView
	if e := json.Unmarshal(data, &view); e != nil || len(view.Ports) != 1 {
		t.Fatal(e, view)
	}
	p := view.Ports[0]
	if p.State != "applied" || p.Port != 20001 || p.Protocol != "both" || !slices.Equal(p.Upstream, []string{"a"}) || !slices.Equal(p.Services, []string{"diag"}) || !slices.Equal(p.Allow, []string{"10.1.0.1/32"}) || !slices.Contains(p.Reasons[p.Allow[0]], "literal") {
		t.Fatal(p)
	}
	data, _ = admin.call(t, "GET /inbound-access?service=diag&revision=2", "", 200)
	if e := json.Unmarshal(data, &view); e != nil || len(view.Ports) != 2 {
		t.Fatal(e, view)
	}
	l := a.Listeners[0]
	tcp := &flowWatch{Issue: "acl"}
	udp := &flowWatch{Issue: "oneway"}
	s.mu.Lock()
	s.flows.nodes = map[string]*flowNode{"ix": {rows: map[string]*flowWatch{l.ID + "/tcp": tcp, l.ID + "/udp": udp}, issues: map[string]string{l.ID + "/udp": "oneway", l.ID + "/tcp": "acl"}}}
	s.mu.Unlock()
	dashboard, err := s.dashboardState("https://example.test", "session", "")
	if err != nil || dashboard.ProtocolAlerts[l.ID]["tcp"] != "acl" || dashboard.ProtocolAlerts[l.ID]["udp"] != "oneway" || dashboard.Alerts[l.ID] != "acl" {
		t.Fatal(err, dashboard.ProtocolAlerts)
	}
	state := spec.State{Plan: spec.Plan{Listeners: []spec.Listener{l}}}
	alerts := func(scope string) map[string]string {
		out := map[string]string{}
		s.flowAlertsFor(state, out, nil, scope)
		return out
	}
	both := alerts("both")
	if len(both) != 2 || len(alerts("")) != 2 {
		t.Fatal(both)
	}
	for _, proto := range []string{"tcp", "udp"} {
		one := alerts(proto)
		if len(one) != 1 || !strings.Contains(one[flowNoticeKey(l, proto)], strings.ToUpper(proto)) {
			t.Fatal(proto, one)
		}
	}
	tcp.LastReply = 1
	tcp.Issue = ""
	delta := noticeDiff(both, alerts("both"), "", "")
	if delta == nil || !strings.Contains(delta.Message, "TCP") || strings.Contains(delta.Message, "UDP") || !strings.Contains(delta.Message, "已解除") {
		t.Fatal(delta)
	}
	if err := s.saveNotices(noticeSettings{Threshold: 90, RouteProtocol: "bad"}); err == nil {
		t.Fatal("invalid protocol")
	}
	if err := s.saveNotices(noticeSettings{Threshold: 90, RouteAlerts: true, RouteProtocol: "udp"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadNotices(s.db)
	if err != nil || cfg.RouteProtocol != "udp" {
		t.Fatal("notification protocol", err)
	}
	// Do not present a historical policy as live after de-registration.
	if _, err = s.registration("ix", true); err != nil {
		t.Fatal(err)
	}
	data, _ = admin.call(t, fmt.Sprintf("GET /inbound-access?revision=%d&node=ix", view.Revision), "", 200)
	if e := json.Unmarshal(data, &view); e != nil || len(view.Ports) != 1 || view.Ports[0].State != "offline" {
		t.Fatal(e, view)
	}
}
