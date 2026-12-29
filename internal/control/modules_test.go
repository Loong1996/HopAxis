package control

import (
	"database/sql"
	"encoding/json"
	"github.com/Loong1996/HopAxis/v2/internal/dnsupdate"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"strings"
	"testing"
	"time"
)

func TestNoticeDNSAndModuleAccess(t *testing.T) {
	s, _ := fixture(t)
	guest := testConsole(t, s)
	for _, path := range []string{"notifications", "dns", "nodes/a/ports?protocol=tcp", "maintenance"} {
		guest.call(t, "GET /"+path, "", 401)
	}
	admin := guest.login(t)
	admin.call(t, "POST /notifications", `{"enabled":true,"threshold":90,"destination":{"kind":"webhook","secret":"http://invalid.example"}}`, 422)
	admin.call(t, "POST /notifications", `{"enabled":false,"threshold":90,"destination":{"kind":"webhook","secret":"https://example.invalid/secret-token"}}`, 200)
	out, _ := admin.call(t, "GET /notifications", "", 200)
	if strings.Contains(string(out), "secret-token") {
		t.Fatal("secret leak")
	}
	admin.call(t, "POST /notifications/test", "{}", 409)
	admin.call(t, "POST /maintenance", `{"nodes":["a"],"action":"upgrade","version":"not-a-version"}`, 422)
	admin.call(t, "POST /maintenance", `{"nodes":["a"],"action":"proxy","proxy":"https://invalid"}`, 422)
	admin.call(t, "GET /nodes/ix/ports?protocol=tcp", "", 200)
}
func TestNodeSelectionAndAlertConditions(t *testing.T) {
	now := time.Now().UTC()
	ipA, ipB := "192.0.2.1", "192.0.2.2"
	busy := 99.0
	st := spec.State{Catalog: spec.Catalog{Nodes: []spec.Node{{ID: "a", Address: ipA}, {ID: "b", Address: ipB}}, Services: []spec.Service{{ID: "eg", WarnBytes: 5}}}, Nodes: []spec.NodeStatus{{ID: "a", Enrolled: true, LastSeen: &now}, {ID: "b", Enrolled: true, Online: true, Resources: &spec.Resources{CPU: &busy, SampledAt: now}}}, Usage: []spec.Usage{{Day: now.Format(time.DateOnly), Role: "entry", ServiceID: "eg", RX: 4, TX: 1}}}
	r := dnsupdate.Rule{Nodes: []string{"a", "b"}, Family: "A"}
	if v, e := chooseAddress(r, st); e != nil || v.String() != ipB {
		t.Fatal(v, e)
	}
	a := noticeCondition(noticeSettings{Threshold: 90}, st, now)
	if len(a) != 3 {
		t.Fatal(a)
	}
	st.Nodes[0].Online = true
	if v, e := chooseAddress(r, st); e != nil || v.String() != ipA {
		t.Fatal(v, e)
	}
	st.Nodes[0].Online = false
	st.Nodes[1].Online = false
	if _, err := chooseAddress(r, st); err == nil {
		t.Fatal("empty source not rejected")
	}
	raw, _ := json.Marshal(st)
	if strings.Contains(string(raw), "secret-token") {
		t.Fatal("secret leak")
	}
}

func TestDNSReferenceGuard(t *testing.T) {
	s, c := fixture(t)
	old := c
	c.Nodes = c.Nodes[:1]
	p, err := s.preview("admin", 1, c, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.Update(func(tx *sql.Tx) error {
		return saveDNS(tx, dnsState{Rule: dnsupdate.Rule{ID: "unit", Profile: "local", Zone: "example.org", Name: "edge", Nodes: []string{"ix"}, Family: "A"}})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.apply("admin", p.ID); err == nil || !strings.Contains(err.Error(), "DNS") {
		t.Fatal("stale removal", err)
	}
	if _, err := s.preview("admin", 1, c, nil); err == nil || !strings.Contains(err.Error(), "DNS") {
		t.Fatal("missing DNS protection", err)
	}
	if _, err := s.preview("admin", 1, old, nil); err != nil {
		t.Fatal("unrelated change blocked", err)
	}
	admin := testConsole(t, s).login(t)
	admin.call(t, "DELETE /dns/unit", "", 200)
	if _, err := s.preview("admin", 1, c, nil); err != nil {
		t.Fatal("stale DNS lock", err)
	}
}
