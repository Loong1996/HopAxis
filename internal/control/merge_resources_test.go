package control

import (
	"bytes"
	"database/sql"
	"net/netip"
	"reflect"
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Prepare a real pending network on the source through the normal authorization
// path. A migration may preserve the topology for manual review, but it must
// not carry over peer approval, credentials or commands to the target site.
func TestMergeGroupedTunnelIsolation(t *testing.T) {
	source := isolatedMergeSite(t)
	start, err := current(source.db)
	settlementCheck(t, err)
	sourceCatalog := start.Catalog
	sourceCatalog.AccessGroups = []spec.AccessGroup{{ID: "entrance", Name: "入口", Default: "deny", Rules: []spec.AccessRule{{Action: "allow", Regions: []string{"CN-GD"}}}}}
	sourceCatalog.Templates = append(sourceCatalog.Templates, spec.Template{ID: "access-route", Name: "访问规则演示", Driver: "native", Protocol: "tcp", AccessGroup: "entrance", Paths: []spec.Path{{Entry: "a"}}})
	sourceCatalog.EntryGroups = []spec.EntryGroup{{ID: "front", Name: "Front", Nodes: []string{"a"}}}
	sourceCatalog.ExitGroups = []spec.ExitGroup{{ID: "back", Name: "Back", Nodes: []string{"ix"}}}
	if j := submit(t, source, sourceCatalog, start.Revision); j.Status != "succeeded" {
		t.Fatalf("source catalog %s", j.Status)
	}
	start, err = current(source.db)
	settlementCheck(t, err)
	for _, node := range []string{"a", "ix"} {
		cert := join(t, source, node)
		_, err := source.exchange(cert, spec.Report{Status: spec.NodeStatus{ID: node, Drivers: []string{"gost-relay", spec.ManagedWGFeature, "wireguard-v1"}}})
		settlementCheck(t, err)
	}
	definition := wgDefinition{Name: "eu", MTU: 1380, Members: []wgMember{
		{Node: "a", Local: netip.MustParseAddr("fd92::2")},
		{Node: "ix", Local: netip.MustParseAddr("fd92::3"), Outer: netip.MustParseAddr("10.1.0.2"), Listen: 25601, External: 25601},
	}, Edges: []wgEdge{{From: "a", To: "ix", Ports: []uint16{20002}}}}
	settlementCheck(t, source.db.Update(func(tx *sql.Tx) error {
		_, e := wgChange(tx, wgEdit{Action: "save", Confirm: true, Catalog: start.Revision, Definition: definition})
		return e
	}))
	beforeSource, err := loadManagedWG(source.db)
	settlementCheck(t, err)
	if beforeSource.Revision == 0 || beforeSource.Networks["eu"] == nil {
		t.Fatal("source network was not persisted")
	}

	target := isolatedMergeSite(t)
	before, err := current(target.db)
	settlementCheck(t, err)
	admin := testConsole(t, target).login(t)
	payload, req := mergePlainInput(t, source)
	conflicts := callMerge(t, admin, "preview", req, payload, 200)
	if len(conflicts.Problems) != 2 {
		t.Fatalf("unexpected conflicts %+v", conflicts.Problems)
	}
	for _, c := range conflicts.Problems {
		if c.Kind != "node" || !slices.Contains(c.Options, "copy") {
			t.Fatalf("wrong node choice %+v", c)
		}
		req.Decisions = append(req.Decisions, MergeDecision{Key: c.Key, Action: "copy", Reason: "Independently verified offline second site"})
	}
	confirmation, preview := reviewMerge(t, admin, req, payload)
	if preview.Counts["tunnel"].Held != 1 {
		t.Fatalf("unexpected network summary %+v", preview.Counts)
	}
	a, ix := mappedMerge(t, preview, "node", "a"), mappedMerge(t, preview, "node", "ix")
	if a == "a" || ix == "ix" || a == ix {
		t.Fatal("new site aliases unexpectedly reused the target peers")
	}
	accepted := callMerge(t, admin, "apply", confirmation, payload, 200)
	if accepted.Status != "applied" {
		t.Fatal(accepted.Status)
	}
	after, err := current(target.db)
	settlementCheck(t, err)
	groupID := mappedMerge(t, preview, "access", "entrance")
	linked := selfTemplateByID(after.Catalog, mappedMerge(t, preview, "template", "access-route"))
	if groupID == "entrance" || len(after.Catalog.AccessGroups) != 1 || after.Catalog.AccessGroups[0].ID != groupID || linked.AccessGroup != groupID {
		t.Fatal("access group binding was lost while merging")
	}
	entries, exits := after.Catalog.EntryGroups, after.Catalog.ExitGroups
	if len(entries) != 1 || len(exits) != 1 || entries[0].ID != mappedMerge(t, preview, "entry", "front") || exits[0].ID != mappedMerge(t, preview, "exit", "back") || !slices.Equal(entries[0].Nodes, []string{a}) || !slices.Equal(exits[0].Nodes, []string{ix}) {
		t.Fatalf("invalid mapped groups %+v %+v", entries, exits)
	}
	live, err := loadManagedWG(target.db)
	settlementCheck(t, err)
	if len(live.Networks) != 0 || live.Revision != 0 || !reflect.DeepEqual(before.Plan.Listeners, after.Plan.Listeners) || !reflect.DeepEqual(before.Plan.Routes, after.Plan.Routes) {
		t.Fatal("unintended tunnel or traffic change")
	}
	response, _ := admin.call(t, "GET /merge?id="+accepted.ID+"&kind=tunnel&source=eu", "", 200)
	for _, field := range []string{"peers", "remove", "epoch", "version", "compatibility", "public", "private"} {
		if bytes.Contains(response, []byte("\""+field+"\"")) {
			t.Fatalf("live field %s in held definition", field)
		}
	}
	held := accessRead[wgDefinition](t, response)
	expected := beforeSource.Networks["eu"].wgDefinition
	expected.Name = mappedMerge(t, preview, "tunnel", "eu")
	expected.Members[0].Node = a
	expected.Members[1].Node = ix
	expected.Edges[0].From = a
	expected.Edges[0].To = ix
	if !reflect.DeepEqual(held, expected) {
		t.Fatalf("held definition %+v expected %+v", held, expected)
	}
	payload2, req2 := mergePlainInput(t, source)
	again, _ := reviewMerge(t, admin, req2, payload2)
	if r := callMerge(t, admin, "apply", again, payload2, 200); r.Status != "unchanged" || r.Next != accepted.Next || r.Counts["tunnel"].Reused != 1 {
		t.Fatalf("unexpected duplicate result %s %+v", r.Status, r.Counts)
	}
	t.Log("Source peer authorizations omitted. Both groups and network aliases remapped, no active target command or route, second merge unchanged.")
}
