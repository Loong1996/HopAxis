package control

import (
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/hostguard"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestSourceDailyHistoryConsentFiltersAndExpiry(t *testing.T) {
	s, _ := fixture(t)
	admin := testConsole(t, s).login(t)
	const path = "POST /sources/geography"
	admin.call(t, path, `{"history":true}`, 409)
	admin.call(t, "POST /sources", `{"action":"enable","confirm":true,"days":91,"hours":24}`, 422)
	admin.call(t, "POST /sources", `{"action":"enable","confirm":true,"days":30,"duration_hours":720,"hours":24,"regions":[{"cidr":"10.0.0.0/8","name":"内部"}]}`, 200)
	admin.call(t, "POST /sources", `{"action":"configure","days":31,"hours":24}`, 422)
	admin.call(t, "POST /sources", `{"action":"configure","days":30,"hours":24,"kernel":true}`, 422)
	a := &s.sources
	hour := time.Now().Unix() / 3600
	a.mu.Lock()
	add := func(day int64, ip, node, service, owner string, rx uint64) {
		a.add(sourceRecord{sourceKey{netip.MustParseAddr(ip), node, service}, hour - day*24, owner}, rx, 9)
	}
	add(9, "223.5.5.5", "a", "entry", "one", 10)
	add(9, "223.5.5.5", "a", "entry", "one", 12)
	add(9, "223.5.5.5", "ix", "second", "two", 1)
	add(9, "8.8.8.8", "a", "entry", "one", 2)
	add(0, "10.0.0.1", "a", "entry", "one", 3)
	add(30, "10.0.0.2", "a", "entry", "one", 40)
	a.mu.Unlock()
	get := func(q string) sourceGeoReport {
		raw, _ := admin.call(t, path, q, 200)
		var out sourceGeoReport
		if json.Unmarshal(raw, &out) != nil || strings.Contains(string(raw), "223.5.5.5") {
			t.Fatal("expected masked response")
		}
		return out
	}
	if v := get("{}"); v.RX != 3 {
		t.Fatal("hourly TTL", v)
	}
	if v := get(`{"history":true}`); v.RX != 28 || len(v.Daily) != 2 || v.Daily[0].Clients != 2 || v.Daily[0].RX != 25 || !slices.Contains(v.Provinces, "ZJ") || !slices.Contains(v.Countries, "US") {
		t.Fatal(v)
	}
	if v := get(`{"history":true,"node":"a","country":"CN","province":"ZJ","service":"entry","owner":"one"}`); v.Total != 1 || v.RX != 22 || len(v.Daily) != 1 {
		t.Fatal(v)
	}
	if v := get(`{"history":true,"custom":"内部"}`); v.RX != 3 {
		t.Fatal(v)
	}
	admin.call(t, path, `{"history":true,"exact":true}`, 422)
	admin.call(t, "POST /sources", `{"action":"configure","hours":24,"days":5}`, 200)
	if v := get(`{"history":true}`); v.RX != 3 {
		t.Fatal("retention reduction", v)
	}
	a.mu.Lock()
	a.prune(hour + 720)
	revoked := a.session == "" && a.daily == nil && a.records == nil && a.tickets == nil
	a.mu.Unlock()
	if !revoked {
		t.Fatal("expired lease retained IPs")
	}
	admin.call(t, path, `{"history":true}`, 409)
}

func TestSourceKernelTicketAndRevocation(t *testing.T) {
	s, _ := fixture(t)
	admin := testConsole(t, s).login(t)
	admin.call(t, "POST /sources", `{"action":"enable","confirm":true,"hours":24,"days":30,"kernel":true}`, 200)
	a := &s.sources
	// Seed a committed listener projection, without installing any host rules.
	s.mu.Lock()
	s.heartbeat = &heartbeatIndex{revision: 42, entries: map[string]bool{"a": true}}
	a.mu.Lock()
	a.revision = 42
	a.listeners = map[string]map[string]string{"a": {"nat": "entry"}}
	a.kernelEntries = map[string]map[string]bool{"a": {"nat": true}}
	a.mu.Unlock()
	s.mu.Unlock()
	r := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{spec.SourceFeature}}}
	send := func() spec.Reply {
		s.mu.Lock()
		defer s.mu.Unlock()
		var reply spec.Reply
		s.sourceExchange(r, &reply)
		return reply
	}
	reply := send()
	if slices.Contains(reply.Features, hostguard.Conntrack) {
		t.Fatal("legacy node granted kernel collection")
	}
	r.Status.Drivers = append(r.Status.Drivers, hostguard.Conntrack)
	r.Sources = &spec.SourceReport{Ticket: reply.Sources.Ticket, Rows: []spec.SourceRow{{Listener: "nat", IP: "10.1.2.3", RX: 8}}}
	reply = send()
	if !slices.Contains(reply.Features, hostguard.Conntrack) || len(a.records) != 0 {
		t.Fatal("prior ticket lacked kernel consent")
	}
	r.Sources.Ticket = reply.Sources.Ticket
	send()
	send()
	if len(a.records) != 1 || len(a.daily) != 1 {
		t.Fatal("kernel accounting missing")
	}
	for _, x := range a.daily {
		if x.RX != 8 {
			t.Fatal("replay counted")
		}
	}
	admin.call(t, "POST /sources", `{"action":"configure","hours":24,"days":30,"kernel":false}`, 200)
	if slices.Contains(send().Features, hostguard.Conntrack) || len(a.daily) != 0 || len(a.records) != 0 {
		t.Fatal("kernel authorization was not revoked")
	}
}
