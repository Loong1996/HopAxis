package control

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestForwardMethodsPatterns(t *testing.T) {
	f := func(v spec.Template, want ...string) {
		t.Helper()
		var got []string
		for _, m := range forwardMethods {
			if methodMatch(v, m.ID) {
				got = append(got, m.ID)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%+v yielded %v want %v", v, got, want)
		}
	}
	tpl := spec.Template{Driver: "gost", Protocol: "both", Paths: []spec.Path{{Entry: "a"}}}
	f(tpl, "driver/gost", "mode/direct", "protocol/tcp", "protocol/udp")
	tpl.Protocol = "udp"
	tpl.Paths[0].Mapping = "m"
	f(tpl, "driver/gost", "mode/mapping", "protocol/udp")
	tpl.Paths = nil
	tpl.GroupPath = &spec.Path{Hops: []string{"ix"}}
	tpl.ExitGroup = "exits"
	tpl.WireGuard = "t"
	f(tpl, "driver/gost", "mode/forward", "mode/chain", "mode/exits", "mode/private", "protocol/udp")
	tpl.GroupPath = nil
	tpl.ExitGroup = ""
	tpl.Paths = []spec.Path{{Entry: "a"}}
	tpl.Policy = &spec.ExitPolicy{Strategy: "reverse", Exits: []string{"y"}}
	f(tpl, "driver/gost", "mode/reverse", "mode/private", "protocol/udp")
	for _, v := range []string{"mode/mixed", "native", "driver/other", "protocol/Both"} {
		if _, err := normalizeMethods([]string{v}); err == nil {
			t.Fatal("unknown method", v)
		}
	}
}

func TestForwardMethodsAcrossPlansAndProducts(t *testing.T) {
	s, c := fixture(t)
	admin := testConsole(t, s).login(t)
	c.Templates = []spec.Template{{ID: "t", Driver: "native", Protocol: "tcp", Allow: []string{"192.0.2.1"}, Paths: []spec.Path{{Entry: "ix"}}}}
	stale, e := s.preview("admin", 1, c, nil)
	settlementCheck(t, e)
	admin.call(t, targetPreview, `{"revision":1,"version":0,"action":"set","targets":[],"disabled_methods":["driver/native","driver/native"]}`, 422)
	q := targetCheck(t, admin, `{"revision":1,"version":0,"action":"set","targets":[],"disabled_methods":["protocol/udp","driver/native"]}`)
	if !slices.Equal(q.Suspended, []string{"driver/native", "protocol/udp"}) {
		t.Fatal(q.Suspended)
	}
	targetConfirm(t, admin, q)
	if _, e = s.apply("admin", stale.ID); e == nil || !strings.Contains(e.Error(), "全局停用") {
		t.Fatal(e)
	}
	if err := pre24Rollback(s.db); err == nil {
		t.Fatal("allowed downgrade")
	}
	// Old forms cannot silently clear server-side restrictions.
	targetConfirm(t, admin, targetCheck(t, admin, `{"revision":1,"version":1,"action":"set","targets":["example.test:80"]}`))
	for _, actor := range []string{"admin", "key:write", "selfservice:portal:alice", "member-rollout:a"} {
		if _, e := s.preview(actor, 1, c, nil); e == nil {
			t.Fatal(actor)
		}
	}
	if guardSaleMethods(s.db, c, "t", nil) == nil || guardSaleMethods(s.db, c, "", &selfGrant{Templates: []selfOption{{ID: "t"}}}) == nil {
		t.Fatal("unavailable plan purchasable")
	}
	targetConfirm(t, admin, targetCheck(t, admin, `{"revision":1,"version":2,"action":"set","targets":[],"disabled_methods":[]}`))
	settlementCheck(t, guardSaleMethods(s.db, c, "t", nil))
	_, e = s.preview("admin", 1, c, nil)
	settlementCheck(t, e)
}

func TestForwardMethodsActiveStopAndResume(t *testing.T) {
	f := newSettlementSite(t)
	admin := testConsole(t, f.Server).login(t)
	cur, e := current(f.db)
	settlementCheck(t, e)
	c := cur.Catalog
	c.Services = []spec.Service{{ID: "held", Name: "line", TemplateID: "tpl", Target: "dest.test:443"}}
	submit(t, f.Server, c, cur.Revision)
	targetFinish(t, f)
	update := func(block bool) {
		t.Helper()
		q := targetCheck(t, admin, "")
		v := true
		m := []string{}
		if block {
			m = append(m, "driver/"+c.Templates[0].Driver)
		}
		body, _ := json.Marshal(targetCommand{Revision: &q.Revision, Version: &q.Version, Action: "set", Targets: []string{}, Automatic: &v, DisabledMethods: m})
		result := targetCheck(t, admin, string(body))
		action := "restore"
		if block {
			action = "stop"
		}
		if len(result.Services) != 1 || result.Services[0].Planned != action {
			t.Fatalf("%+v", result.Services)
		}
		targetConfirm(t, admin, result)
		targetFinish(t, f)
		next, e := current(f.db)
		settlementCheck(t, e)
		if next.Catalog.Services[0].Disabled != block {
			t.Fatal("unexpected state")
		}
	}
	update(true)
	update(false)
}
