package planner

import (
	"reflect"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestResolveResourceGroups(t *testing.T) {
	c := spec.Catalog{
		Nodes:       []spec.Node{{ID: "a"}, {ID: "b"}, {ID: "hk"}, {ID: "sg"}, {ID: "ix"}},
		EntryGroups: []spec.EntryGroup{{ID: "south", Name: "入口", Nodes: []string{"b", "a"}}},
		ExitGroups:  []spec.ExitGroup{{ID: "out", Name: "出口", Nodes: []string{"hk", "sg"}}},
		Templates:   []spec.Template{{ID: "t", EntryGroup: "south", ExitGroup: "out", Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}, Policy: &spec.ExitPolicy{Strategy: "failover"}}},
	}
	if _, e := ResolveCatalog(c); e == nil {
		t.Fatal("new group member received an implicit direct path")
	}
	c.Templates[0].GroupPath = &spec.Path{}
	first, e := ResolveCatalog(c)
	if e != nil {
		t.Fatal(e)
	}
	got := first.Templates[0]
	if len(c.Templates[0].Policy.Exits) > 0 || len(c.Templates[0].Paths) != 1 {
		t.Fatal("mutated preview input")
	}
	if !reflect.DeepEqual(got.Paths, []spec.Path{{Entry: "b"}, {Entry: "a", Hops: []string{"ix"}}}) || !reflect.DeepEqual(got.Policy.Exits, []string{"hk", "sg"}) {
		t.Fatal(got)
	}
	second, e := ResolveCatalog(first)
	if e != nil || !reflect.DeepEqual(first, second) {
		t.Fatal("resolve is not idempotent", e)
	}
	second.EntryGroups[0].Nodes = []string{"a"}
	second.ExitGroups[0].Nodes = []string{"sg", "hk"}
	third, e := ResolveCatalog(second)
	if e != nil || len(third.Templates[0].Paths) != 1 || third.Templates[0].Paths[0].Entry != "a" || third.Templates[0].Policy.Exits[0] != "sg" {
		t.Fatal(e)
	}
	c.EntryGroups[0].Nodes = []string{"a", "a"}
	if _, e := ResolveCatalog(c); e == nil {
		t.Fatal("duplicate accepted")
	}
	c.EntryGroups = nil
	if _, e := ResolveCatalog(c); e == nil {
		t.Fatal("deleted group accepted")
	}
}
