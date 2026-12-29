package control

import (
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestExternalTransportPlan(t *testing.T) {
	s, c := fixture(t)
	c.Services = []spec.Service{{ID: "main", Name: "cert", Target: "upstream.test:443", Port: 19951, TemplateID: "t"}}
	for _, driver := range []string{"fxp-v1", "fxp-v2udp", "fxp-v3"} {
		c.Templates = []spec.Template{{ID: "t", Driver: driver, Protocol: "udp", Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}, Allow: []string{"192.0.2.0/24"}}}
		result, e := s.preview("admin", 1, c, nil)
		if e != nil {
			t.Fatal(driver, e)
		}
		p := result.Plan
		if len(p.Listeners) != 2 || len(p.Routes) != 1 || len(p.Order) != 2 || p.Order[0] != "ix" {
			t.Fatal("missing exit assignment", p)
		}
		var secret string
		for _, id := range p.Order {
			a := spec.Assignment{Listeners: listeners(p, id)}
			if err := s.db.Update(func(tx *sql.Tx) error { return hydrate(tx, &a) }); err != nil {
				t.Fatal(err)
			}
			l := a.Listeners[0]
			if l.FXP == nil || len(l.FXP.Key) != 64 || l.Target != "upstream.test:443" || l.Driver != driver {
				t.Fatal("bad runtime assignment")
			}
			if id == "ix" {
				if l.FXP.Endpoint != "" || l.FXP.LinkID != l.ID || !slices.Equal(l.Allow, []string{"10.1.0.1/32"}) {
					t.Fatal("wrong exit authorization")
				}
				secret = l.FXP.Key
			} else if secret != l.FXP.Key || l.FXP.Endpoint != "10.1.0.2:20001" {
				t.Fatal("entry does not match exit")
			}
		}
		raw, e := json.Marshal(result)
		if e != nil || strings.Contains(string(raw), secret) {
			t.Fatal("preview contains secret")
		}
		if driver == "fxp-v2udp" {
			c.Templates[0].Protocol = "both"
			plan, e := planner.Build(c, p)
			if e != nil {
				t.Fatal(e)
			}
			for _, l := range plan.Listeners {
				if l.FXP == nil || l.FXP.Protocol != "both" || l.Role == "transit" && l.Protocol != "udp" {
					t.Fatal("invalid carrier", l)
				}
			}
			c.Templates[0].Protocol = "udp"
		}
		c.Templates[0].Paths[0].Hops = nil
		if _, e := planner.Build(c, p); e == nil {
			t.Fatal("external transport missing exit")
		}
	}
}

func TestQuotaMasksOnlyAuthorizedDynamicExits(t *testing.T) {
	p := spec.Plan{Routes: []spec.Route{
		{Entry: "A", ListenerIDs: []string{"one", "fixed"}},
		{Entry: "A", Exits: []spec.ExitBranch{{NodeID: "X", ListenerID: "reverse"}}},
		{Entry: "A", Exits: []spec.ExitBranch{{NodeID: "X", ListenerID: "primary"}, {NodeID: "Y", ListenerID: "secondary"}}},
		{Entry: "C", Exits: []spec.ExitBranch{{NodeID: "X", ListenerID: "different"}, {NodeID: "Z", ListenerID: "different2"}}},
	}}
	if !slices.Equal(blockedForEntry("A", map[string]bool{"X": true}, p, p), []string{"primary"}) {
		t.Fatal("selection mask affects unrelated routes")
	}
	if len(blockedForEntry("A", nil, p)) != 0 {
		t.Fatal("disabled quota affected exit")
	}
}
