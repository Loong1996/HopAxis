package planner

import (
	"reflect"
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/access"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func accessFixture() spec.Catalog {
	return spec.Catalog{
		Nodes: []spec.Node{
			{ID: "a", Address: "192.0.2.1", EgressIP: "198.51.100.1"}, {ID: "b", Address: "192.0.2.2"},
			{ID: "ix", Address: "192.0.2.10", Pool: "22000-22002"}, {ID: "egress", Address: "192.0.2.11", Pool: "23000-23002"},
		},
		AccessGroups: []spec.AccessGroup{{ID: "home", Name: "家庭", Default: "deny", Rules: []spec.AccessRule{{Action: "allow", Sources: []string{"home.example.test"}}}}},
		Templates: []spec.Template{{ID: "one", Driver: "gost", Protocol: "both", AccessGroup: "home", Paths: []spec.Path{
			{Entry: "a", Hops: []string{"ix", "egress"}}, {Entry: "b", Hops: []string{"ix", "egress"}},
		}}},
		Services: []spec.Service{{ID: "first", Port: 15001, TemplateID: "one", Target: "203.0.113.10:443"}, {ID: "second", Port: 15002, TemplateID: "one", Target: "203.0.113.10:443"}},
	}
}

func TestAccessGroupOnlyEntries(t *testing.T) {
	c := accessFixture()
	before, err := Build(c, spec.Plan{})
	if err != nil {
		t.Fatal(err)
	}
	c.AccessGroups[0].Rules[0].Sources = []string{"replaced.example.test"}
	after, err := Build(c, before)
	if err != nil {
		t.Fatal(err)
	}
	if len(before.Listeners) != 6 || len(after.Listeners) != 6 || len(after.Changes) != 4 {
		t.Fatal(after.Changes)
	}
	for _, l := range after.Listeners {
		if l.Role == "entry" {
			if len(l.Allow) != 0 || l.AccessGroup != "home" || l.AccessRevision != access.Revision(c.AccessGroups[0]) {
				t.Fatal(l)
			}
			continue
		}
		if l.AccessGroup != "" || l.AccessRevision != "" {
			t.Fatal("a client policy reached IX")
		}
		if !slices.ContainsFunc(before.Listeners, func(prev spec.Listener) bool { return reflect.DeepEqual(prev, l) }) {
			t.Fatal("IX listener changed", l)
		}
		want := []string{"192.0.2.10/32"}
		if l.NodeID == "ix" {
			want = []string{"192.0.2.2/32", "198.51.100.1/32"}
		}
		if !slices.Equal(l.Allow, want) {
			t.Fatal(l)
		}
	}
	c.AccessGroups[0].Name = "renamed"
	noRestart, e := Build(c, after)
	if e != nil || len(noRestart.Changes) > 0 {
		t.Fatal(noRestart.Changes, e)
	}
}

func TestAccessGroupInvalidAndKernel(t *testing.T) {
	c := accessFixture()
	groups := c.AccessGroups
	c.AccessGroups = nil
	if _, e := Build(c, spec.Plan{}); e == nil {
		t.Fatal("dangling reference")
	}
	c.AccessGroups = groups
	c.Templates[0].Allow = []string{"0.0.0.0/0"}
	if _, e := Build(c, spec.Plan{}); e == nil {
		t.Fatal("two permission sources")
	}
	c.Templates[0].Allow = nil
	c.Templates[0].Paths = []spec.Path{{Entry: "a"}}
	c.Nodes[0].Bind = "192.0.2.1"
	for _, d := range []string{"iptables", "nftables"} {
		c.Templates[0].Driver = d
		for _, v := range []string{"home.example.test", "2001:db8::/48", "192.0.2.0/24"} {
			c.AccessGroups[0].Rules[0].Sources = []string{v}
			p, e := Build(c, spec.Plan{})
			if v == "192.0.2.0/24" {
				if e != nil || len(p.Listeners) != 2 || !slices.Equal(p.Listeners[0].Allow, []string{v}) || p.Listeners[0].AccessGroup != "" {
					t.Fatal(p, e)
				}
			} else if e == nil {
				t.Fatal("kernel permissions silently weakened", v)
			}
		}
	}
}
