package control

import (
	"database/sql"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"testing"
	"time"
)

func TestLogicalUsageDedupAndHistory(t *testing.T) {
	s, _ := fixture(t)
	c := snapshot{Catalog: spec.Catalog{Templates: []spec.Template{{ID: "chain", EntryGroup: "G", ExitGroup: "X", Paths: []spec.Path{{Entry: "a"}, {Entry: "b"}}}}, Services: []spec.Service{{ID: "one", Owner: "A", TemplateID: "chain"}}}, Plan: spec.Plan{Routes: []spec.Route{{ServiceID: "one", Entry: "a", ListenerIDs: []string{"a/one", "shared"}}, {ServiceID: "one", Entry: "b", ListenerIDs: []string{"b/one", "shared"}}}}}
	today := time.Now().UTC().Format(time.DateOnly)
	save := func() {
		if e := s.db.Update(func(tx *sql.Tx) error { return saveLogicalLinks(tx, c) }); e != nil {
			t.Fatal(e)
		}
	}
	usage := func(id, key string, n uint64) {
		t.Helper()
		if e := s.db.Update(func(tx *sql.Tx) error {
			return saveBatch(tx, id, spec.Batch{ID: key, Usage: []spec.Usage{
				{Day: today, NodeID: id, Role: "entry", ServiceID: "one", ListenerID: id + "/one", TX: n << 30},
				{Day: today, NodeID: id, Role: "transit", ServiceID: "one", ListenerID: "shared", RX: 5 << 30},
			}})
		}); e != nil {
			t.Fatal(e)
		}
	}
	check := func(group string, history bool, n uint64) {
		t.Helper()
		v, e := logicalUsage(s.db, c, "entry", group, today, today, history, nil, 0)
		if e != nil || v.Total != n<<30 || v.Total > 0 && v.Rules != 1 {
			t.Fatal(group, history, v, e)
		}
	}
	save()
	usage("a", "batch-00001", 2)
	usage("b", "batch-00002", 3)
	usage("a", "batch-00001", 2)
	check("G", false, 5)
	c.Plan.Routes = c.Plan.Routes[:1]
	c.Catalog.Templates[0].Paths = c.Catalog.Templates[0].Paths[:1]
	save()
	check("G", false, 5)
	c.Catalog.Templates[0].EntryGroup = "Z"
	save()
	usage("a", "batch-00003", 1)
	check("G", true, 5)
	check("G", false, 0)
	check("Z", false, 6)
	check("Z", true, 1)
	v, e := logicalUsage(s.db, c, "mine", "", today, today, false, map[string]bool{}, 0)
	if e != nil || v.Total != 0 || v.Rules != 0 {
		t.Fatal("unauthorized", v, e)
	}
	c.Catalog.Services = nil
	c.Plan.Routes = nil
	save()
	check("G", true, 5)
	check("Z", true, 1)
	t.Log("2 GiB + 3 GiB = 5 GiB. Removed entry retained; new group received 1 GiB after change. Transit excluded.")
}

func TestLogicalUsageFirstUpgradeRetainsOriginalAssignment(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(Options{DataDir: dir, Password: "temporary-upgrade-admin"})
	if err != nil {
		t.Fatal(err)
	}
	today := time.Now().UTC().Format(time.DateOnly)
	c := snapshot{Revision: 1, Catalog: spec.Catalog{
		Nodes:     []spec.Node{{ID: "east", Address: "192.0.2.41"}},
		Templates: []spec.Template{{ID: "old", EntryGroup: "retired", Paths: []spec.Path{{Entry: "east"}}}},
		Services:  []spec.Service{{ID: "web", Owner: "before", TemplateID: "old"}},
	}, Plan: spec.Plan{Routes: []spec.Route{{ServiceID: "web", Entry: "east", ListenerIDs: []string{"before-id"}}}}}
	err = s.db.Update(func(tx *sql.Tx) error {
		if e := commitVersion(tx, c, spec.Job{Actor: "admin"}); e != nil {
			return e
		}
		if _, e := tx.Exec("DELETE FROM kv WHERE k=?", logicalLinksKey); e != nil {
			return e
		}
		return saveBatch(tx, "east", spec.Batch{ID: "old-use-0001", Usage: []spec.Usage{
			{Day: today, Role: "entry", NodeID: "east", ServiceID: "web", ListenerID: "before-id", RX: 1024},
			{Day: today, Role: "entry", NodeID: "east", ServiceID: "old-removed", ListenerID: "no-link", RX: 4096},
		}})
	})
	closeErr := s.Close()
	if err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	app, err := Open(Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.db.Update(func(tx *sql.Tx) error {
		return commitVersion(tx, snapshot{Revision: 2}, spec.Job{Actor: "admin"})
	}); err != nil {
		t.Fatal(err)
	}
	historical, err := logicalUsage(app.db, snapshot{}, "entry", "retired", today, today, true, nil, 0)
	if err != nil || historical.Rules != 1 || historical.Total != 1024 || historical.RefCount != 0 {
		t.Fatal(historical, err)
	}
	all, err := logicalUsage(app.db, snapshot{}, "all", "", today, today, true, nil, 0)
	if err != nil || !all.Missing || all.Total != 1024 {
		t.Fatal("orphan legacy samples must indicate an incomplete total", all, err)
	}
	c.Catalog.Services[0].Owner = "another-account"
	c.Plan.Routes[0].ListenerIDs = []string{"after-id"}
	view, err := logicalUsage(app.db, c, "mine", "", today, today, false, map[string]bool{logicalIdentity(c.Catalog.Services[0]): true}, 0)
	if err != nil || view.Missing || view.Total != 0 {
		t.Fatal("old listener or orphan leaked to another account", view, err)
	}
}
