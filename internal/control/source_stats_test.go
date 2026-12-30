package control

import (
	"encoding/json"
	"net/netip"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestSourceStatsRetentionAndRanking(t *testing.T) {
	ip := netip.MustParseAddr("2001:db8::1")
	k := sourceKey{ip, "a", "one"}
	stats := sourceStats{hours: 2, limitedAt: 98, records: map[sourceRecord]sourceCounters{
		{sourceKey: k, hour: 98}:  {RX: 100},
		{sourceKey: k, hour: 99}:  {RX: 2},
		{sourceKey: k, hour: 100}: {TX: 3},
	}}
	stats.prune(100)
	if stats.limitedAt != 0 || len(stats.records) != 2 {
		t.Fatal("expired records retained")
	}
	stats.hours = 1
	stats.prune(100)
	if len(stats.records) != 1 || stats.records[sourceRecord{sourceKey: k, hour: 100}].TX != 3 {
		t.Fatal("retention reduction")
	}
	data := sourceOverview{sourceSettings: sourceSettings{Hours: 1, Regions: []sourceRegion{{"2001:db8::/32", "本地"}, {"2001:db8::/64", "西区"}}}}
	rows := map[sourceKey]sourceCounters{k: {RX: 2}, {ip, "ix", "two"}: {TX: 9}}
	for i := range 202 {
		rows[sourceKey{netip.AddrFrom4([4]byte{127, 0, 0, byte(i + 1)}), "a", "one"}] = sourceCounters{RX: 4}
	}
	data.rank(rows)
	if data.Total != 203 || len(data.Sources) != 200 || len(data.Sources[0].Routes) != 2 || data.Sources[0].Region != "西区" ||
		len(data.Areas) != 2 || data.Areas[0].Clients != 202 || data.Areas[1].Clients != 1 || data.Areas[1].TX != 9 {
		t.Fatal("IP and region totals should cover all retained routes before truncating the ranking")
	}
}

func TestSourceStatsPrivacy(t *testing.T) {
	s, c := fixture(t)
	peer := join(t, s, "a")
	c.Templates = []spec.Template{{ID: "t", Driver: "native", Allow: []string{"127.0.0.1"}, Protocol: "tcp", Paths: []spec.Path{{Entry: "a"}}}}
	c.Services = []spec.Service{{ID: "s", TemplateID: "t", Port: 20001, Target: "127.0.0.1:21413"}}
	submit(t, s, c, 1)
	r := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{"native", spec.SourceFeature}}}
	exchange := func() spec.Reply {
		reply, e := s.exchange(peer, r)
		if e != nil {
			t.Fatal(e)
		}
		return reply
	}
	target := exchange().Target
	if target == nil || len(target.Listeners) == 0 {
		t.Fatal("missing listener assignment")
	}
	r.Applied, r.Operation = target.Generation, target.Operation
	if exchange().Sources != nil {
		t.Fatal("default collection")
	}
	guest := testConsole(t, s)
	guest.call(t, "GET /sources", "", 401)
	admin := guest.login(t)
	admin.call(t, "POST /staff", `{"username":"alice","password":"alice-login-test","role":"observer","mfa":false}`, 200)
	loginStaff(t, guest, staffCredentials).call(t, "GET /sources", "", 403)
	admin.call(t, "POST /sources", `{"action":"enable","hours":24}`, 422)
	admin.call(t, "POST /sources", `{"action":"enable","confirm":true,"hours":24,"regions":[{"cidr":"1.2.3.4/16","name":"bad"}]}`, 422)
	const start = `{"action":"enable","confirm":true,"hours":24,"regions":[{"cidr":"127.0.0.0/8","name":"A"},{"cidr":"127.0.0.0/24","name":"B"}]}`
	admin.call(t, "POST /sources", start, 200)
	p := exchange().Sources
	if p == nil {
		t.Fatal("no collection policy")
	}
	r.Sources = &spec.SourceReport{Ticket: p.Ticket, Rows: []spec.SourceRow{
		{IP: "127.0.0.22", Listener: target.Listeners[0].ID, RX: 8, TX: 12},
		{IP: "::1", Listener: target.Listeners[0].ID, RX: 3},
		{IP: "127.0.0.5", Listener: "unassigned", RX: 88},
	}}
	exchange()
	exchange()
	view := func() sourceOverview {
		raw, _ := admin.call(t, "GET /sources", "", 200)
		var out sourceOverview
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	out := view()
	if out.Total != 2 || len(out.Areas) != 2 || out.Areas[0].Region != "B" || out.Sources[0].TX != 12 || out.Sources[0].Routes[0].Service != "s" {
		t.Fatalf("%+v", out)
	}
	for _, path := range []string{"GET /state", "GET /audit"} {
		raw, _ := admin.call(t, path, "", 200)
		if strings.Contains(string(raw), "127.0.0.22") {
			t.Fatal("leak")
		}
	}
	admin.call(t, "POST /sources", `{"action":"stop"}`, 200)
	if exchange().Sources != nil || view().Total != 0 {
		t.Fatal("not stopped")
	}
	admin.call(t, "POST /sources", start, 200)
	exchange()
	if view().Total != 0 {
		t.Fatal("stale report retained")
	}
	admin.call(t, "POST /apps", `{"action":"disable","id":"sources","revision":1}`, 200)
	admin.call(t, "GET /sources", "", 404)
	admin.call(t, "POST /apps", `{"action":"enable","id":"sources","revision":2}`, 200)
	if view().Enabled {
		t.Fatal("implicit restart")
	}
}
