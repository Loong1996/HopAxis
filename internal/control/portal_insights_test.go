package control

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPortalInsightsScope(t *testing.T) {
	f, _ := productSiteWithQuota(t, 1<<30)
	original, _ := selfCurrent(t, f)
	grant := testCustomerGrant()
	inventoryPost(t, f.admin, "/selfservice", selfCommand{Account: f.user, Action: "grant", Revision: original.Revision, Grant: &grant}, 200)
	id := productCreate(t, f, manualSelfSource, 21000)
	cur, _ := selfCurrent(t, f)
	route := cur.Plan.Routes[0]
	now := time.Now().UTC()
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		if e := saveBatch(tx, route.Entry, spec.Batch{ID: "insight-test-01", Usage: []spec.Usage{
			{Day: now.Format(time.DateOnly), NodeID: route.Entry, Role: "entry", ServiceID: id, ListenerID: route.ListenerIDs[0], TX: 2592, RX: 128},
			{Day: now.AddDate(0, 0, -8).Format(time.DateOnly), NodeID: route.Entry, Role: "entry", ServiceID: id, ListenerID: route.ListenerIDs[0], TX: 8},
		}}); e != nil {
			return e
		}
		input := probeInput{Kind: "tcp", ServiceID: id, Entry: route.Entry}
		job := probeRun{Fingerprint: routeSignature(cur, input), Summary: probeSummary{probeInput: input, ID: "probe1", Created: now.Add(-time.Minute), Finished: true, Steps: []probeStep{
			{Node: "sensitive-node", Target: "private.invalid", Result: spec.ProbeResult{Attempts: 3, Received: 2, Average: 10}},
			{Node: "hidden-node", Target: "secret.invalid", Result: spec.ProbeResult{Attempts: 3, Received: 1, Average: 40}},
		}}}
		if err := job.saveLatency(tx); err != nil {
			return err
		}
		job.Fingerprint, job.Summary.ID = "previous-path", "old"
		return job.saveLatency(tx)
	}))
	const path = "/portal/insights"
	q := insightQuery{Account: f.user, Days: 7}
	read := func(want int) portalInsight {
		t.Helper()
		result := inventoryPost(t, f.alice, path, q, want)
		for _, secret := range []string{"sensitive-node", "private.invalid", "secret.invalid", "45.244.", route.Endpoint, id, "listener_id", "target_host", "10.1.0."} {
			if strings.Contains(string(result), secret) {
				t.Fatal("internal value disclosed", secret)
			}
		}
		var out portalInsight
		settlementCheck(t, json.Unmarshal(result, &out))
		return out
	}
	out := read(200)
	if out.Account != f.user || out.Entries == 0 || out.Usage.Total != 2720 || out.Focus != insightHandle(f.user, id) || !out.Live || len(out.Paths) != 1 || len(out.Paths[0]) != 2 || len(out.Paths[0][1].Regions) != 1 {
		t.Fatalf("projection %+v", out)
	}
	if len(out.Timing) != 1 || out.Timing[0].Average != 20 || out.Timing[0].Received != 3 || out.Timing[0].Attempts != 6 {
		t.Fatal(out.Timing)
	}
	inventoryPost(t, f.bob, path, q, 401)
	inventoryPost(t, f.admin, path, q, 401)
	inventoryPost(t, f.bob, path, insightQuery{Account: f.sponsor, Days: 7, Focus: out.Focus}, 404)
	q.Days = 8
	read(422)
	q.Days = 30
	q.Focus = out.Focus
	if got := read(200); got.Usage.Total != 2728 {
		t.Fatalf("%+v", got.Usage)
	}
	live := map[string]any{"account": f.user, "focus": out.Focus, "revision": out.Revision}
	result := inventoryPost(t, f.alice, "/portal/service-live", live, 200)
	if strings.Contains(string(result), id) || !strings.Contains(string(result), out.Focus) {
		t.Fatal("live scope", string(result))
	}
	inventoryPost(t, f.bob, "/portal/service-live", live, 401)
	live["account"] = f.sponsor
	inventoryPost(t, f.bob, "/portal/service-live", live, 404)
	live["account"], live["revision"] = f.user, out.Revision-1
	inventoryPost(t, f.alice, "/portal/service-live", live, 409)
	q.Focus = "missing"
	read(404)
	f.alice.call(t, "GET /map/sharing", "", 401)
	inventoryPost(t, f.admin, "/map/sharing", mapPolicy{Hops: true}, 200)
	inventoryPost(t, f.admin, "/map/sharing", mapPolicy{Hops: true}, 409)
	inventoryPost(t, f.admin, "/map/sharing", mapPolicy{Version: 1}, 200)
}
func TestPortalMapSharingRoundAndRevoke(t *testing.T) {
	point := &spec.Location{Latitude: -12.354, Longitude: 167.814}
	c := spec.Catalog{Nodes: []spec.Node{{ID: "entry", Location: point}, {ID: "hidden", Location: point}}, Destinations: []spec.Destination{{ID: "far", Location: point}}}
	path := spec.Route{Entry: "entry", Endpoint: "10.0.0.1:443", ListenerIDs: []string{"a", "b"}}
	index := map[string]spec.Listener{"b": {NodeID: "hidden"}}
	for _, share := range []bool{false, true, false} {
		policy := mapPolicy{Entries: share, Hops: share, Destinations: share}
		paths, truncated := insightPaths(nil, c, index, path, spec.Service{DestinationID: "far"}, policy, nil)
		if truncated || len(paths) != 1 || share && len(paths[0]) != 3 || !share && len(paths[0]) != 2 {
			t.Fatal(paths)
		}
		for _, stage := range paths[0] {
			if !share && len(stage.Regions) != 0 || share && (len(stage.Regions) != 1 || stage.Regions[0].Latitude != -12 || stage.Regions[0].Longitude != 168) {
				t.Fatal(stage)
			}
		}
	}
}
func TestPortalInsightsFixedPlanStop(t *testing.T) {
	f := &directSite{inventorySite: newInventorySite(t)}
	f.offer(t, "active", 1)
	inventoryPost(t, f.alice, "/portal/action", inventoryPurchase(f.user, f.plan, "0"), 200)
	f.finish(t)
	data := inventoryPost(t, f.alice, "/portal/insights", insightQuery{Account: f.user, Days: 7}, 200)
	var out portalInsight
	settlementCheck(t, json.Unmarshal(data, &out))
	if out.Entries == 0 || out.Focus == "" || strings.Contains(string(data), "cs-") {
		t.Fatal(string(data))
	}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		sid, _, _, err := readSubscription(tx, f.user, f.plan)
		if err != nil {
			return err
		}
		_, err = tx.Exec("INSERT INTO commerce_subscriptions VALUES(?,?,?,?) ON CONFLICT(account,plan) DO UPDATE SET service=excluded.service,expires=excluded.expires", f.user, f.plan, sid, int64(0))
		return err
	}))
	raw := inventoryPost(t, f.alice, "/portal/insights", insightQuery{Account: f.user, Days: 7}, 200)
	var ended portalInsight
	settlementCheck(t, json.Unmarshal(raw, &ended))
	if ended.Entries != 0 || ended.Live || len(ended.Paths) != 0 {
		t.Fatal("ended contract has live geography")
	}
	inventoryPost(t, f.alice, "/portal/service-live", map[string]any{"account": f.user, "revision": out.Revision, "focus": out.Focus}, 404)
}
