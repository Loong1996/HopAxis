package control

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/geodata"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func sampleGeoBundle(t *testing.T, version string) geoUpdate {
	t.Helper()
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	z.Write([]byte("HXGEO01\n" + version + strings.Repeat("Z", 96)))
	for _, width := range []int{6, 18, 8, 20} {
		if e := binary.Write(z, binary.BigEndian, uint32(width)); e != nil {
			t.Fatal(e)
		}
		z.Write(make([]byte, width))
	}
	if e := z.Close(); e != nil {
		t.Fatal(e)
	}
	return geoUpdate{Action: "upload", Confirm: true, Licensed: true, Body: buf.Bytes(), Digest: fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))}
}

func TestSourceGeoAtomicUpdatesAndFallback(t *testing.T) {
	s, _ := fixture(t)
	m, d, e := s.sources.geo.current(s.db)
	ip := netip.MustParseAddr("223.5.5.5")
	if e != nil || d.Lookup(ip).Province != "ZJ" {
		t.Fatal(e)
	}
	candidate := sampleGeoBundle(t, "2026-12-25")
	candidate.Revision = m.Revision
	for _, bad := range []func(*geoUpdate){
		func(q *geoUpdate) { q.Licensed = false }, func(q *geoUpdate) { q.Confirm = false }, func(q *geoUpdate) { q.Digest = geodata.BuiltinDigest },
		func(q *geoUpdate) { q.Revision = "stale" }, func(q *geoUpdate) { q.Body = q.Body[:len(q.Body)-1] },
	} {
		q := candidate
		bad(&q)
		if _, e = s.activateGeo(q); e == nil {
			t.Fatal("unverified update")
		}
	}
	m, e = s.activateGeo(candidate)
	if e != nil {
		t.Fatal(e)
	}
	var fresh geoCache
	_, d, e = fresh.current(s.db)
	if e != nil || d.Lookup(ip).Kind != "unknown" {
		t.Fatal("expected synthetic empty index", e)
	}
	if _, e = s.activateGeo(candidate); e == nil {
		t.Fatal("replayed update")
	}
	if e = persist.Save(s.db, m.Active.key(0), []byte("corrupt")); e != nil {
		t.Fatal(e)
	}
	var damaged geoCache
	_, d, e = damaged.current(s.db)
	if e == nil || d.Lookup(ip).Kind != "unavailable" {
		t.Fatal("lost index")
	}
	read := geoResolver(d, []sourceRegion{{"223.5.0.0/16", "local"}})
	if read.lookup(ip).Custom != "local" {
		t.Fatal("CIDR fallback missing")
	}
	m, e = s.activateGeo(geoUpdate{Action: "rollback", Confirm: true, Revision: m.Revision})
	if e != nil || m.Active.Slot != 0 {
		t.Fatal(e, m)
	}
	if _, e = s.activateGeo(geoUpdate{Action: "rollback", Confirm: true, Revision: m.Revision}); e == nil {
		t.Fatal("reinstalled corrupted index")
	}
	candidate.Revision = m.Revision
	if _, e = s.activateGeo(candidate); e != nil {
		t.Fatal(e)
	}
}

func TestSourceGeoPrivacySharedOwnerAndRetention(t *testing.T) {
	s, _ := fixture(t)
	web := testConsole(t, s)
	admin := web.login(t)
	web.call(t, "POST /sources/geography", "{}", 401)
	admin.call(t, "POST /sources/geography", `{"lookup":"8.8.8.8"}`, 409)
	admin.call(t, "POST /sources", `{"action":"enable","confirm":true,"hours":72,"regions":[{"cidr":"10.0.0.0/8","name":"internal"},{"cidr":"10.1.0.0/16","name":"local"}]}`, 200)
	now := time.Now().UTC()
	hour := now.Unix() / 3600
	a := &s.sources
	a.mu.Lock()
	a.gapAt = hour
	a.limitedAt = hour
	for i, v := range []struct {
		ip, service, owner string
		ago                int64
	}{
		{"223.5.5.5", "common", "one", 25}, {"223.5.5.5", "common", "two", 0},
		{"2400:3200::1", "other", "two", 0}, {"8.8.8.8", "third", "one", 0}, {"10.1.2.3", "fourth", "one", 0},
		{"223.5.5.5", "other", "two", 0}, {"192.0.2.1", "blocked", "", 0}, {"240c::6666", "old", "old", 73},
	} {
		key := sourceRecord{sourceKey{netip.MustParseAddr(v.ip), "a", v.service}, hour - v.ago, v.owner}
		a.records[key] = sourceCounters{RX: uint64(i + 1), TX: 1}
	}
	a.mu.Unlock()
	fetch := func(filter string) (sourceGeoReport, string) {
		t.Helper()
		raw, _ := admin.call(t, "POST /sources/geography", filter, 200)
		var r sourceGeoReport
		if e := json.Unmarshal(raw, &r); e != nil {
			t.Fatal(e)
		}
		return r, string(raw)
	}
	r, text := fetch("{}")
	if strings.Contains(text, `"city"`) || strings.Contains(text, `"asn"`) {
		t.Fatal("masked detail leak")
	}
	exact, _ := fetch(`{"lookup":"223.5.5.5","exact":true,"confirm":true}`)
	if exact.Lookup == nil || exact.Lookup.City == "" || exact.Lookup.ASName == "" || exact.Lookup.ASN == 0 {
		t.Fatal("missing details", exact.Lookup)
	}
	for _, s := range exact.Sources {
		if s.Address == "223.5.5.5" && s.Detail != exact.Lookup.Detail {
			t.Fatal(s)
		}
	}
	if !r.Gap || !r.Limited || r.Shared != 1 || r.Total != 5 || r.Matched != 4 || r.IPv6 != 1 || r.IPv4 != 4 || r.RX != 28 {
		t.Fatal("bad aggregation", r)
	}
	if strings.Contains(text, "223.5.5.5") || strings.Contains(text, "2400:3200::1") || strings.Contains(text, `"old"`) || !strings.Contains(text, "local") {
		t.Fatal("privacy or retention failure")
	}
	r, _ = fetch(`{"owner":"one","service":"common"}`)
	if r.RX != 1 || r.Total != 1 {
		t.Fatal("historical ownership", r)
	}
	r, _ = fetch(`{"owner":"two","service":"common"}`)
	if r.RX != 2 || r.Total != 1 {
		t.Fatal("reused service identity", r)
	}
	today := now.Format(time.DateOnly)
	r, _ = fetch(`{"from":"` + today + `","until":"` + today + `"}`)
	if r.RX != 27 {
		t.Fatal("date range", r)
	}
	admin.call(t, "POST /sources/geography", `{"exact":true}`, 422)
	_, text = fetch(`{"exact":true,"confirm":true}`)
	if !strings.Contains(text, "223.5.5.5") {
		t.Fatal("missing authorized detail")
	}
	admin.call(t, "POST /sources", `{"action":"stop"}`, 200)
	r, _ = fetch("{}")
	if r.Enabled || r.Total != 0 || r.Gap || r.Limited || len(r.Owners) > 0 {
		t.Fatal("stale private data", r)
	}
}
