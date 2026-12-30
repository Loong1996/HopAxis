package control

import (
	"context"
	"errors"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestMapLookupRequiresApprovedRoutes(t *testing.T) {
	s, c := fixture(t)
	c.Templates = []spec.Template{{ID: "edge", Driver: "native", Protocol: "tcp", Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "a"}}}}
	c.Services = []spec.Service{{ID: "demo", TemplateID: "edge", Target: "customer.invalid:10000", Disabled: true}}
	submit(t, s, c, 1)
	guest := testConsole(t, s)
	admin := guest.login(t)
	const route = "POST /map/locations"
	const body = `{"revision":2,"services":["demo"],"resolve":true}`
	guest.call(t, route, body, 401)
	admin.call(t, route, `{"revision":1,"services":["demo"]}`, 409)
	admin.call(t, route, `{"revision":2,"services":["other"]}`, 404)
	admin.call(t, route, `{"revision":2,"services":["demo"],"host":"other.invalid"}`, 400)
	send := func(lookup mapResolver) locationRow {
		req := httptest.NewRequest("POST", "/map/locations", strings.NewReader(body))
		req.AddCookie(admin.cookie)
		out, e := s.resolveMap(req, lookup)
		if e != nil {
			t.Fatal(e)
		}
		rows := out.(mapResult).Rows
		for _, row := range rows {
			if row.Key == "services/demo" {
				return row
			}
		}
		t.Fatal(rows)
		return locationRow{}
	}
	resolved := send(func(ctx context.Context, net, name string) ([]netip.Addr, error) {
		if net != "ip" || name != "customer.invalid." {
			t.Errorf("unapproved DNS %s", name)
		}
		return []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("2400:3200::1"), netip.MustParseAddr("::ffff:8.8.8.8"), netip.MustParseAddr("fc00::1")}, nil
	})
	if resolved.Stale || len(resolved.Regions) != 2 || resolved.Cached == 0 || resolved.Missing != 0 {
		t.Fatalf("regions %+v", resolved)
	}
	stale := send(func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, errors.New("AAAA timed out")
	})
	if !stale.Stale || stale.Cached != resolved.Cached || len(stale.Regions) != 2 {
		t.Fatalf("lost last good regions %+v", stale)
	}
	raw, _ := admin.call(t, route, `{"revision":2,"services":["demo"]}`, 200)
	if strings.Contains(string(raw), "8.8.8.8") || strings.Contains(string(raw), "customer.invalid") || !strings.Contains(string(raw), `"code"`) {
		t.Fatal(string(raw))
	}
	// Session expiry while the resolver runs cannot change the cache.
	req := httptest.NewRequest("POST", "/map/locations", strings.NewReader(body))
	req.AddCookie(admin.cookie)
	_, e := s.resolveMap(req, func(context.Context, string, string) ([]netip.Addr, error) {
		s.mu.Lock()
		clear(s.sessions)
		s.mu.Unlock()
		return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
	})
	if e == nil {
		t.Fatal("session changed")
	}
	var saved mapAddresses
	if e = tgLoad(s.db, mapCacheKey, &saved); e != nil || len(saved[nameKey("customer.invalid")].Addresses) != 2 {
		t.Fatal(saved, e)
	}
}

func TestMapTargetGroupsAndManualCoordinates(t *testing.T) {
	var cur snapshot
	cur.Catalog = spec.Catalog{Templates: []spec.Template{{ID: "t", Paths: []spec.Path{{Entry: "a", Hops: []string{"b"}}}}}, Nodes: []spec.Node{{ID: "a", Address: "8.8.8.8", Location: &spec.Location{Latitude: 30}}, {ID: "b", Address: "10.0.0.1"}}, Destinations: []spec.Destination{{ID: "made", Location: &spec.Location{Latitude: 35}}}, Services: []spec.Service{
		{ID: "a", TemplateID: "t", Target: "[2400:3200::1]:44", Targets: &spec.TargetPool{Addresses: []string{"[2400:3200::1]:44", "8.8.8.8:42"}}},
		{ID: "b", TemplateID: "t", DestinationID: "made", Target: "private.invalid:35"},
	}}
	if _, err := mapInventory(cur, make([]string, 257)); err == nil {
		t.Fatal("too many routes")
	}
	hosts, e := mapInventory(cur, []string{"a", "b"})
	if e != nil || len(hosts) != 2 || len(hosts["nodes/b"]) != 1 || len(hosts["services/a"]) != 2 || hosts["services/a"][0] != "2400:3200::1" {
		t.Fatal(hosts, e)
	}
	_, _, e = runMapDNS(context.Background(), func(context.Context, string, string) ([]netip.Addr, error) { t.Error("attempted DNS"); return nil, nil }, hosts, time.Now().UnixMilli())
	if e != nil {
		t.Fatal(e)
	}
}
