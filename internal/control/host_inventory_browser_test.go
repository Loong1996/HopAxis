package control

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestHostInventoryBrowserV24(t *testing.T) {
	engine := os.Getenv("HOPAXIS_TEST_HOST_UI")
	if engine != "chromium" && engine != "webkit" {
		t.Skip("set HOPAXIS_TEST_HOST_UI=chromium or webkit")
	}
	s, guest := noticeRuleFixture(t)
	admin := guest.login(t)
	_, user := bulletinUser(t, s, guest, "inventory@example.test")
	peer := join(t, s, "a")
	now := time.Now().UTC()
	cpu := 38.5
	st := spec.NodeStatus{ID: "a", Drivers: []string{"native", spec.CommunicationFeature}, Resources: &spec.Resources{CPU: &cpu, SampledAt: now, HasLoad: true, Load: [3]float64{0.25, 0, 0}, Addresses: []string{"10.1.0.1"}}, RXRate: 125000, TXRate: 250000}
	hostCheck(t, s.db.Update(func(tx *sql.Tx) error {
		for _, hours := range []int{-70, -48, -26} {
			if e := sampleResources(tx, "a", st, now.Add(time.Duration(hours)*time.Hour)); e != nil {
				return e
			}
		}
		return nil
	}))
	// The isolated fixture uses synthetic replies only. No real Node executes a query.
	admin.call(t, "POST /hosts/a/public-exit", themeJSON(t, map[string]any{"identity": identity.Fingerprint(peer), "confirm": true, "ipv4": true}), 200)
	report := spec.Report{Status: st}
	reply, e := s.exchange(peer, report)
	hostCheck(t, e)
	for _, f := range reply.Features {
		if grant, ok := strings.CutPrefix(f, spec.PublicExitFeature); ok {
			raw := themeJSON(t, map[string]any{"public_exit": spec.PublicExitSample{At: now.Unix(), Grant: grant, IPv4: "8.8.4.4"}})
			hostCheck(t, json.Unmarshal([]byte(raw), &report))
		}
	}
	_, e = s.exchange(peer, report)
	hostCheck(t, e)
	// Local bookkeeping samples exercise every dashboard dimension. No
	// payment callback, provider, listener or forwarding command is run.
	hostCheck(t, s.db.Update(func(tx *sql.Tx) error {
		cur, e := current(tx)
		if e != nil {
			return e
		}
		cur.Revision++
		cur.Catalog.Services = []spec.Service{{ID: "ss-a", Name: "示例线路", Owner: "selfservice-" + user, Disabled: true}}
		if e = commitVersion(tx, cur, spec.Job{Actor: "admin"}); e != nil {
			return e
		}
		if e = persist.Save(tx, logicalLinksKey, map[string]logicalLink{"listener-a": {Service: "ss-a", Label: "示例线路", Node: "a", Owner: "selfservice-" + user, Spans: []scopeChange{{}}}}); e != nil {
			return e
		}
		if e = persist.Save(tx, "selfservice/"+user, selfRecord{Owned: map[string]bool{"ss-a": true}}); e != nil {
			return e
		}
		var samples []spec.Usage
		for day, n := range []uint64{20, 16, 7, 12, 3, 9, 4} {
			samples = append(samples, spec.Usage{Day: now.AddDate(0, 0, -day).Format(time.DateOnly), NodeID: "a", Role: "entry", ServiceID: "ss-a", ListenerID: "listener-a", RX: n << 20, TX: n << 19})
		}
		if e = saveBatch(tx, "a", spec.Batch{ID: "inventory-batch-ui", Usage: samples}); e != nil {
			return e
		}
		if _, e = tx.Exec("INSERT INTO pay_orders(id,account,request,provider,merchant,live,cents,state,created,settled,transaction_id) VALUES(?,?,?,?,?,?,?,?,?,?,?)", "a", user, "a", "fixture", "local", 1, 123, "paid", now.Unix(), now.Unix(), "local-order"); e != nil {
			return e
		}
		return persist.Save(tx, hostJournalKey, hostJournal{Events: []hostTransition{{now.Unix(), "a", true}}})
	}))
	s.sources.mu.Lock()
	s.sources.session = "host-ui"
	s.sources.hours = 24
	s.sources.records = map[sourceRecord]sourceCounters{{sourceKey{netip.MustParseAddr("223.5.5.5"), "a", "ss-a"}, now.Unix() / 3600, user}: {RX: 10 << 20}}
	s.sources.mu.Unlock()
	ctx, stop := context.WithTimeout(t.Context(), 90*time.Second)
	defer stop()
	cmd := exec.CommandContext(ctx, "python3", "-B", "testdata/host_inventory.py")
	input, _ := json.Marshal([]string{engine, strings.TrimSuffix(admin.base, "/api/v2"), admin.cookie.Name, admin.cookie.Value, user})
	cmd.Stdin = bytes.NewReader(input)
	out, e := cmd.CombinedOutput()
	if e != nil {
		t.Fatalf("%v: %.3000s", e, bytes.ReplaceAll(out, []byte(admin.cookie.Value), []byte("[redacted]")))
	}
	t.Log(string(out))
}
