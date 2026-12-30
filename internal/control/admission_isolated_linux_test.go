//go:build linux && hopaxis_isolated

package control

import (
	"bytes"
	"database/sql"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Loopback-only Linux tests use distinct 127/8 aliases in a networkless
// container. No host firewall entries or privileged network changes.
func liveAdmission(t *testing.T, ids ...string) (*pathLab, webClient) {
	t.Helper()
	if os.Getenv("HOPAXIS_LAB_ADMISSION") != "1" {
		t.Skip("isolated admission lab only")
	}
	l := newPathLab(t, ids...)
	l.ready(spec.EntryGateFeature)
	l.c.Nodes[0].Pool = "20001-20030"
	l.c.Nodes[1].Pool = "20001-20030"
	l.c.EntryGroups = []spec.EntryGroup{{ID: "south", Name: "South", Nodes: []string{ids[0], ids[1]}}}
	l.c.Templates = []spec.Template{{ID: "tpl", Name: "双入口", Protocol: "both", Driver: "native", Meter: true, EntryGroup: "south", GroupPath: &spec.Path{}, Allow: []string{"127.0.0.0/8"}}}
	return l, testConsole(t, l.s).login(t)
}
func admissionDial(proto, addr, source string) (net.Conn, error) {
	d := net.Dialer{Timeout: time.Second}
	if source != "" {
		if proto == "udp" {
			d.LocalAddr = &net.UDPAddr{IP: net.ParseIP(source)}
		} else {
			d.LocalAddr = &net.TCPAddr{IP: net.ParseIP(source)}
		}
	}
	return d.Dial(proto+"4", addr)
}
func admissionEcho(c net.Conn, n int) bool {
	b := bytes.Repeat([]byte{0x61}, n)
	out := make([]byte, len(b))
	_ = c.SetDeadline(time.Now().Add(1500 * time.Millisecond))
	if _, e := c.Write(b); e != nil {
		return false
	}
	_, e := io.ReadFull(c, out)
	return e == nil && bytes.Equal(out, b)
}
func admissionOnce(proto, addr, source string, n int) bool {
	c, e := admissionDial(proto, addr, source)
	if e != nil {
		return false
	}
	defer c.Close()
	return admissionEcho(c, n)
}
func requireGate(t *testing.T, l *pathLab, id string, on bool) {
	t.Helper()
	c := testConsole(t, l.s).login(t)
	status := func() groupOperation {
		b, _ := c.call(t, "GET /entry-gates?id="+id, "", 200)
		return accessRead[groupOperation](t, b)
	}
	g := status()
	if g.Stop != on {
		action := "stop"
		if !on {
			action = "resume"
		}
		c.call(t, "POST /entry-gates", requestJSON(t, map[string]any{"id": id, "review": g.Review, "confirm": true, "action": action}), 200)
	}
	l.wait("group confirmation", func(st spec.State) bool {
		v := status()
		if v.Stop != on {
			return false
		}
		for _, m := range v.Members {
			if m.Status != "confirmed" {
				return false
			}
		}
		return true
	})
}
func TestEntryDispatchLive(t *testing.T) {
	l, admin := liveAdmission(t, "gz", "sz", "x", "y")
	l.c.ExitGroups = []spec.ExitGroup{{ID: "out", Name: "出口", Nodes: []string{"x", "y"}}}
	tpl := &l.c.Templates[0]
	tpl.Driver = "gost"
	tpl.Policy = &spec.ExitPolicy{Strategy: "ip_hash"}
	tpl.ExitGroup = "out"
	l.c.Services = []spec.Service{{ID: "dynamic", TemplateID: "tpl", Port: 20001, Target: l.target}, {ID: "manual", Disabled: true, TemplateID: "tpl", Port: 20002, Target: l.target}}
	st := l.apply()
	if len(st.Plan.Routes) != 2 {
		t.Fatal("missing group")
	}
	ga, sa := "127.0.0.2:20001", "127.0.0.3:20001"
	l.transfer(ga, true)
	l.transfer(sa, true)
	live, e := admissionDial("tcp", ga, "")
	settlementCheck(t, e)
	defer live.Close()
	if !admissionEcho(live, 16) {
		t.Fatal("initial session")
	}
	correction := func(id string, entry, exclude bool) {
		data, _ := admin.call(t, "GET /dispatch-quota", "", 200)
		rows := accessRead[[]dispatchReport](t, data)
		var cur dispatchReport
		for _, v := range rows {
			if v.Node == id {
				cur = v
			}
		}
		if !cur.Enabled {
			rule := dispatchRule{Node: id, Direction: "both", Cycle: "daily", Threshold: 100, QuotaBytes: 700000000000, ResetDay: 1, IncludeEntries: entry, Enabled: true}
			raw, _ := admin.call(t, "POST /dispatch-quota", requestJSON(t, rule), 200)
			cur.dispatchRule = accessRead[dispatchRule](t, raw)
			cur.Start, cur.Reset = cur.window(time.Now())
		}
		var set uint64 = 600000000000
		if exclude {
			set = 800000000000
		}
		cmd := map[string]any{"node": id, "version": cur.Version, "start": cur.Start, "raw": cur.Raw, "correct": set, "key": identity.Random(), "reason": "isolated invoice", "confirm": true}
		raw, _ := admin.call(t, "POST /dispatch-quota/correct", requestJSON(t, cmd), 200)
		again, _ := admin.call(t, "POST /dispatch-quota/correct", requestJSON(t, cmd), 200)
		if !bytes.Equal(raw, again) {
			t.Fatal("duplicate correction")
		}
		t.Logf("invoice %s %d bytes, expected excluded %t", id, set, exclude)
	}
	endpoints := func(n int) {
		want := 200
		if n == 0 {
			want = 404
		}
		data, _ := admin.call(t, "GET /services/dynamic/endpoints", "", want)
		if n > 0 && len(accessRead[struct{ Endpoints []any }](t, data).Endpoints) != n {
			t.Fatal("wrong published endpoints", n)
		}
	}
	correction("gz", true, true)
	requireGate(t, l, "south", false)
	endpoints(1)
	if !admissionEcho(live, 16) {
		t.Fatal("quota terminated established session")
	}
	l.transfer(ga, false)
	l.transfer(sa, true)
	requireGate(t, l, "south", true)
	endpoints(0)
	if admissionEcho(live, 16) {
		t.Fatal("group did not terminate session")
	}
	correction("gz", true, false)
	requireGate(t, l, "south", true)
	l.transfer(ga, false)
	l.stop["sz"]()
	l.start("sz")
	l.ready(spec.EntryGateFeature)
	if admissionOnce("tcp", sa, "", 64) {
		t.Fatal("restart forgot disabled group")
	}
	correction("sz", true, true)
	requireGate(t, l, "south", false)
	endpoints(1)
	l.transfer(ga, true)
	l.transfer(sa, false)
	correction("sz", true, false)
	requireGate(t, l, "south", false)
	endpoints(2)
	if admissionOnce("tcp", "127.0.0.2:20002", "", 10) {
		t.Fatal("resumed manually disabled listener")
	}
	correction("x", false, true)
	// Stop x as a cross-check. Both entries must still use y and the last
	// successful branch must be reported by each entry.
	l.stop["x"]()
	for _, addr := range []string{ga, sa} {
		l.transfer(addr, true)
	}
	l.wait("only y", func(s spec.State) bool {
		n := 0
		for _, node := range s.Nodes {
			for _, x := range node.Exits {
				if x.ServiceID == "dynamic" && x.Branch == 1 {
					n++
				}
			}
		}
		return n == 2
	})
	correction("y", false, true)
	endpoints(0)
	l.wait("no egress", func(s spec.State) bool { return !admissionOnce("tcp", ga, "", 64) && !admissionOnce("tcp", sa, "", 64) })
	l.transfer(ga, false)
	l.transfer(sa, false)
	correction("y", false, false)
	endpoints(2)
	l.wait("restore y", func(s spec.State) bool { return admissionOnce("tcp", ga, "", 64) && admissionOnce("tcp", sa, "", 64) })
	t.Log("PASS live TCP/UDP, two fronts x two exits, no unauthorized direct fallback, manual stop preserved")
}
func TestSharedBudgetLive(t *testing.T) {
	l, admin := liveAdmission(t, "gz", "sz")
	const limit = 65536
	l.c.Services = []spec.Service{{ID: "r", TemplateID: "tpl", Port: 20001, Target: l.target, SharedQuota: &spec.SharedQuota{QuotaBytes: limit, Reset: "never", Direction: "total"}},
		{ID: "other", TemplateID: "tpl", Target: l.target, Port: 20002}}
	st := l.apply()
	var entries []string
	for _, r := range st.Plan.Routes {
		if r.ServiceID == "r" {
			entries = append(entries, r.Endpoint)
		}
	}
	view := func() budgetView {
		raw, _ := admin.call(t, "GET /shared-quotas?service=r", "", 200)
		list := accessRead[[]budgetView](t, raw)
		if len(list) != 1 {
			t.Fatal(list)
		}
		return list[0]
	}
	l.wait("two durable wallets", func(spec.State) bool { return len(view().Entries) == 2 && view().Held == limit })
	if len(entries) != 2 {
		t.Fatal(entries)
	}
	for _, ep := range entries {
		if !admissionOnce("tcp", ep, "", 4096) {
			t.Fatal("initial credits", view())
		}
	}
	l.wait("16k spent", func(spec.State) bool { return view().Consumed == 16384 })
	t.Log("base", view())
	l.stop["gz"]()
	l.start("gz")
	l.ready(spec.SharedFeature)
	// Address changes must keep the same quota identity and used bytes.
	l.c.Services[0].Target = "localhost:" + strings.Split(l.target, ":")[1]
	l.apply()
	l.c.Services[0].Target = l.target
	l.apply()
	var ok atomic.Int64
	var group sync.WaitGroup
	for _, addr := range entries {
		group.Go(func() {
			for range 15 {
				if admissionOnce("tcp", addr, "", 1024) {
					ok.Add(1)
				}
			}
		})
	}
	group.Wait()
	if ok.Load() != 24 {
		t.Fatalf("expected 24 additional round trips, got %d %+v", ok.Load(), view())
	}
	l.wait("quota exhausted", func(spec.State) bool { return view().Consumed == limit })
	for _, ep := range entries {
		if admissionOnce("tcp", ep, "", 8) {
			t.Fatal("shared quota exceeded")
		}
		if !admissionOnce("udp", strings.Replace(ep, ":20001", ":20002", 1), "", 256) {
			t.Fatal("other service blocked")
		}
	}
	t.Log("rollup", view())
	if l.sent.Load() != limit/2+512 {
		t.Fatal("payload accounting", l.sent.Load())
	}
	t.Log("PASS concurrent exhaustion across both fronts, target changed twice, persistent Node restart, peer rule unaffected")
}
func TestAccountAdmissionLive(t *testing.T) {
	l, admin := liveAdmission(t, "gz", "sz")
	l.ready(spec.AccountSessionFeature)
	l.c.Destinations = []spec.Destination{{ID: "dst", Name: "回显", Target: l.target}}
	l.apply()
	var uid string
	settlementCheck(t, l.s.db.Update(func(tx *sql.Tx) error {
		var e error
		uid, e = commerceCreate(tx, "admission@test.example", []byte("disabled test login"), "")
		return e
	}))
	rule := accountLimitRule{Account: uid, Enabled: true, MaxIPs: 3, MaxConnections: 5, QuotaBytes: 65536, MultiplierMilli: 1000, Direction: "total", Cycle: "daily", ResetDay: 1}
	admin.call(t, "POST /account-limits", requestJSON(t, rule), 200)
	g := selfGrant{First: 20001, Last: 20020, Limit: 12, Templates: []selfOption{{"tpl", "线路"}}, Destinations: []selfOption{{"dst", "回显"}},
		Limits: &spec.ServiceLimits{QuotaBytes: 32768, Direction: "total", Reset: "never", MultiplierMilli: 1000}}
	admin.call(t, "POST /selfservice", requestJSON(t, selfCommand{Action: "grant", Grant: &g, Account: uid, Revision: l.rev}), 200)
	var first string
	for i := range 10 {
		rec, e := selfLoad(l.s.db, uid)
		settlementCheck(t, e)
		cmd := selfCommand{Account: uid, Action: "create", Key: identity.Random(), Name: fmt.Sprintf("test-%d", i), Template: "tpl", Destination: "dst", Protocol: "both", Port: 20001 + i, Version: rec.Version, Revision: l.rev, Managed: &selfManaged{}}
		if i == 0 {
			cmd.Managed.Limits = &spec.ServiceLimits{QuotaBytes: 8192, Direction: "total", Reset: "never"}
		}
		raw, _ := admin.call(t, "POST /selfservice", requestJSON(t, cmd), 200)
		r := accessRead[map[string]string](t, raw)
		if i == 0 {
			first = r["id"]
		}
		s := l.wait("new managed rule", func(s spec.State) bool { return len(s.Catalog.Services) == i+1 })
		l.rev = s.Revision
	}
	summary := func() accountLimitSummary {
		b, _ := admin.call(t, "GET /account-limits", "", 200)
		rows := accessRead[[]accountLimitSummary](t, b)
		if len(rows) != 1 {
			t.Fatal("account projection")
		}
		return rows[0]
	}
	wallet := func() []budgetView {
		raw, _ := admin.call(t, "GET /shared-quotas?service="+first, "", 200)
		return accessRead[[]budgetView](t, raw)
	}
	l.wait("three limits active", func(spec.State) bool {
		v := summary()
		p := wallet()
		return v.Confirmed == 2 && v.Entries == 20 && len(p) == 2 && p[0].Held == 8192 && p[1].Held == 32768
	})
	var open []net.Conn
	defer func() {
		for _, c := range open {
			c.Close()
		}
	}()
	flow := func(proto, source, entry string, port int, want bool) {
		t.Helper()
		addr := entry + ":" + strconv.Itoa(port)
		c, e := admissionDial(proto, addr, source)
		settlementCheck(t, e)
		if admissionEcho(c, 256) != want {
			t.Fatalf("admission %s source=%s entry=%s want %t", proto, source, addr, want)
		}
		if want {
			open = append(open, c)
		} else {
			c.Close()
		}
	}
	flow("tcp", "127.0.1.1", "127.0.0.2", 20001, true)
	flow("udp", "127.0.1.1", "127.0.0.2", 20002, true)
	flow("tcp", "127.0.1.2", "127.0.0.2", 20003, true)
	flow("tcp", "127.0.1.3", "127.0.0.2", 20004, true)
	flow("tcp", "127.0.1.4", "127.0.0.2", 20005, false)
	flow("tcp", "127.0.1.4", "127.0.0.3", 20005, true)
	flow("tcp", "127.0.1.1", "127.0.0.2", 20006, true)
	flow("tcp", "127.0.1.1", "127.0.0.2", 20007, false)
	l.wait("per-node counts", func(spec.State) bool {
		v := summary()
		for _, p := range v.Sessions {
			if p.Node == "gz" && p.Connections == 5 && p.IPs == 3 && p.Confirmed == 5 {
				return true
			}
		}
		return false
	})
	open[2].Close()
	l.wait("slot released", func(spec.State) bool {
		for _, p := range summary().Sessions {
			if p.Node == "gz" && p.Connections == 4 && p.IPs == 2 {
				return true
			}
		}
		return false
	})
	flow("tcp", "127.0.1.4", "127.0.0.2", 20008, true)
	l.wait("reconciliation", func(spec.State) bool {
		budgets := wallet()
		return summary().Used == 3584 && budgets[0].Consumed == 512 && budgets[1].Consumed == 3584
	})
	log := summary()
	t.Logf("PASS 10 services, 2 nodes, 20 bindings. Sessions=%+v, rule=%d, entitlement=%d, account=%d B", log.Sessions, wallet()[0].Consumed, wallet()[1].Consumed, log.Used)
}
