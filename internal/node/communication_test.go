package node

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func adaptive(t *testing.T, n *Node, now time.Time) {
	t.Helper()
	if e := n.communication.configure(spec.Reply{Features: []string{spec.CommunicationFeature}, Communication: &spec.Communication{Policy: spec.CommunicationPolicy{Mode: "adaptive"}}}, now); e != nil {
		t.Fatal(e)
	}
}
func TestCommunicationActivityAndSafety(t *testing.T) {
	n := meterNode(t, t.TempDir())
	now := time.Now()
	adaptive(t, n, now)
	n.applied.Listeners = []spec.Listener{{Role: "entry", Meter: true}}
	if n.heartbeatInterval(now) != 5 || n.resourcePeriod(now) != 60*time.Second {
		t.Fatal("active defaults")
	}
	n.meter.rx = 5000
	n.meter.tx = 6000
	later := now.Add(61 * time.Second)
	if !n.activity(later) || n.heartbeatInterval(later) != 10 || n.usagePeriod() != 300*time.Second {
		t.Fatal("management bytes or idle listeners blocked idle mode")
	}
	c := &n.communication
	c.hint.Live = true
	c.liveUntil = later.Add(spec.LiveLease)
	if n.resourcePeriod(later) != 3*time.Second || n.heartbeatInterval(later) != 3 {
		t.Fatal("live policy")
	}
	if n.resourcePeriod(c.liveUntil) != 60*time.Second || n.heartbeatInterval(c.liveUntil) != 10 {
		t.Fatal("live lease extended")
	}
	n.meter.business = true
	n.meter.lastBusiness = later
	if !n.activity(later) || n.usagePeriod() != 30*time.Second {
		t.Fatal("idle did not exit")
	}
	n.accountLimits = []spec.AccountLimit{{Pool: "shared"}}
	if n.heartbeatInterval(later) > 2 || n.usagePeriod() > 5*time.Second {
		t.Fatal("account feedback delayed")
	}
	n.accountLimits = nil
	c.source = true
	c.idle = true
	if n.heartbeatInterval(later) != 3 || n.heartbeatInterval(c.liveUntil) != 8 {
		t.Fatal("source authorization at risk")
	}
	c.hint.Policy.Idle = 5
	if n.heartbeatInterval(c.liveUntil) != 5 {
		t.Fatal("source schedule overrode a faster administrative policy")
	}
	c.hint.Policy.Idle = 10
	c.idle = false
	if n.heartbeatInterval(c.liveUntil) != 5 {
		t.Fatal("active source observations delayed")
	}
	c.source = false
	c.hint.Billing = true
	if n.usagePeriod() > 5*time.Second {
		t.Fatal("paid usage delayed")
	}
	c.urgent = true
	if n.heartbeatInterval(later) != 1 || n.usagePeriod() != time.Second {
		t.Fatal("urgent feedback delayed")
	}
	c.urgent = false
	n.backlog = true
	if n.usagePeriod() != time.Second {
		t.Fatal("backlog not paced")
	}
	if err := c.configure(spec.Reply{}, later); err != nil || c.enabled() || n.heartbeatInterval(later) != 2 {
		t.Fatal("legacy downgrade", err)
	}
}
func TestCommunicationFramesAndMalformedEvents(t *testing.T) {
	good := "id: 0\ndata: ready\n\nid: 1\ndata: 1234\n\nid: 1\ndata: 1234\n\nid: 3\ndata: 1280\n\nid: 2\ndata: 1260\n\n: keep\n\n"
	var notices []streamNotice
	m := &managementCounter{}
	read := func(text string) error {
		return readFrames(&http.Response{Body: io.NopCloser(strings.NewReader(text))}, m, func(v streamNotice) { notices = append(notices, v) })
	}
	if e := read(good); e != nil || len(notices) != 4 || !notices[0].ready || notices[1].gap || !notices[2].gap || notices[2].serial != 3 || notices[3].serial != 0 {
		t.Fatal(e, notices)
	}
	if m.get().Month.SSEBytes != uint64(len(good)) {
		t.Fatal("SSE bytes missing")
	}
	for _, raw := range []string{"id: 1\ndata: 1\n\n", "id: token\n\n", strings.Repeat("x", 9000), "event: command\ndata: invalid\n\n"} {
		if e := read(raw); e == nil {
			t.Fatal("accepted malformed frame")
		}
	}
	s := streamSession{changed: make(chan streamNotice, 1)}
	for i := range 10000 {
		s.publish(streamNotice{serial: uint64(i + 1)})
	}
	if v := <-s.changed; v.serial != 10000 || !v.gap {
		t.Fatal("lost latest wake")
	}
}
func TestCommunicationUsageCompactAndThreshold(t *testing.T) {
	for _, count := range []int{0, 1, 10, 100, 2000} {
		p := spec.Pulse{Boot: "session-for-test", Usage: spec.CompactUsage(testBatch(count))}
		raw, e := json.Marshal(p)
		if e != nil {
			t.Fatal(e)
		}
		encoded, zipped := compressPulse(raw, p)
		if count < 10 && zipped || count >= 100 && !zipped {
			t.Fatal("threshold", count)
		}
		if zipped {
			z, e := gzip.NewReader(bytes.NewReader(encoded))
			if e != nil {
				t.Fatal(e)
			}
			decoded, e := io.ReadAll(z)
			z.Close()
			if e != nil || !bytes.Equal(decoded, raw) {
				t.Fatal("gzip mismatch", e)
			}
		}
		p.Delta = &spec.Report{Maintenance: &spec.MaintenanceReceipt{ID: "sensitive"}}
		if _, ok := compressPulse(raw, p); ok {
			t.Fatal("compressed mixed receipt")
		}
	}
}
func TestCommunicationStallSamplingAndLegacyRollback(t *testing.T) {
	n := meterNode(t, t.TempDir())
	before := time.Now().Add(-6 * time.Second)
	n.meter.when = before
	now := time.Now()
	adaptive(t, n, now)
	var attempts atomic.Int64
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		if r.URL.Path == "/api/v2/node/pulse" {
			time.Sleep(60 * time.Millisecond)
			http.NotFound(w, r)
			return
		}
		var report spec.Report
		if json.NewDecoder(r.Body).Decode(&report) != nil || report.Status.ID != "a" {
			t.Error("bad legacy request")
		}
		_ = json.NewEncoder(w).Encode(spec.Reply{})
	}))
	defer srv.Close()
	n.client = srv.Client()
	n.o.Controller = srv.URL
	req := spec.Report{Status: spec.NodeStatus{ID: "a"}, Operation: "stable", Applied: 15}
	n.applied = spec.Assignment{Operation: req.Operation, Generation: req.Applied}
	var reply spec.Reply
	if e := n.sendReport(context.Background(), req, &reply); e != nil {
		t.Fatal(e)
	}
	if n.communication.enabled() || n.applied.Generation != 15 || attempts.Load() != 2 || !n.meter.when.After(before) {
		t.Fatal("fallback lost identity or sampling", attempts.Load())
	}
}
func TestCommunicationCountersUTC(t *testing.T) {
	m := managementCounter{}
	first := time.Date(2026, 12, 30, 23, 59, 58, 0, time.UTC)
	m.roll(first)
	m.sample.Today.Requests = 12
	m.sample.Month.Requests = 12
	m.roll(first.Add(3 * time.Second))
	if m.sample.Today.Requests != 0 || m.sample.Month.Requests != 12 {
		t.Fatal("bad midnight counters")
	}
	m.roll(first.Add(25 * time.Hour))
	if m.sample.Month.Requests != 0 || m.sample.Day != "2027-01-01" {
		t.Fatal("bad month counters")
	}
}

func testBatch(rows int) *spec.Batch {
	if rows == 0 {
		return nil
	}
	b := &spec.Batch{ID: "an-immutable-batch"}
	for i := range rows {
		b.Usage = append(b.Usage, spec.Usage{NodeID: "node-one", Role: "entry", Day: "2026-12-31", ServiceID: fmt.Sprintf("service-%05d", i), ListenerID: fmt.Sprintf("listener-%05d", i), RX: 8192, TX: 4096})
	}
	return b
}
func BenchmarkCommunicationEncoding(b *testing.B) {
	for _, rows := range []int{0, 1, 10, 100, 1000} {
		batch := testBatch(rows)
		old := spec.Report{Status: spec.NodeStatus{ID: "node-one", Drivers: []string{"native", "limits-v1", "observe-v1"}, Interfaces: []string{"eth0"}, Version: "dev"}, Batch: batch}
		for _, codec := range []string{"legacy", "delta", "auto"} {
			b.Run(fmt.Sprintf("%d/%s", rows, codec), func(b *testing.B) {
				b.ReportAllocs()
				var body []byte
				for b.Loop() {
					if codec == "legacy" {
						body, _ = json.Marshal(old)
					} else {
						p := spec.Pulse{Boot: "abcdefghijklmnopqrst", Known: "123456789012345678901234", Usage: spec.CompactUsage(batch)}
						body, _ = json.Marshal(p)
						if codec == "auto" {
							body, _ = compressPulse(body, p)
						}
					}
				}
				b.ReportMetric(float64(len(body)), "entity-B")
			})
		}
	}
}

func TestCommunicationAdmissionDowngradeAndRenegotiation(t *testing.T) {
	n := meterNode(t, t.TempDir())
	gate := spec.EntryGate{Stop: []string{"0123456789abcdef01234567"}}
	if err := n.updateEntryGate(&gate); err != nil {
		t.Fatal(err)
	}
	digest := gate.Digest()
	n.accountLimits = []spec.AccountLimit{{Pool: "protected", Entries: []string{"l"}, MaxIPs: 4, MaxConnections: 6, BytesPerSecond: 100}}
	n.driver.SetAccountLimits(n.accountLimits)
	n.applied = spec.Assignment{Generation: 2, Operation: "current", Listeners: []spec.Listener{{ID: "l", Role: "entry", Shared: []spec.SharedBinding{{ID: "budget"}}}}}
	// Simulate a pre-pulse controller. Its decoder will reject all
	// post-v2.2 fields, including fields nested in existing account samples.
	var attempts atomic.Int64
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		if r.URL.Path == "/api/v2/node/pulse" {
			http.NotFound(w, r)
			return
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		for _, field := range []string{"entry_gate", "shared_usage", "max_ips", "max_connections", "connections", "confirmed"} {
			if bytes.Contains(raw, []byte(`"`+field+`"`)) {
				t.Error("extension reached legacy decoder", field)
				http.Error(w, "bad request", 400)
				return
			}
		}
		_ = json.NewEncoder(w).Encode(spec.Reply{Features: []string{spec.AccountLimitFeature}})
	}))
	defer srv.Close()
	n.o.Controller = srv.URL
	n.client = srv.Client()
	adaptive(t, n, time.Now())
	n.features = []string{spec.SharedFeature, spec.EntryGateFeature, spec.AccountLimitFeature, spec.AccountSessionFeature}
	report := spec.Report{Status: spec.NodeStatus{ID: "a"}, Applied: 2, Operation: "current"}
	n.admissionReport(&report)
	n.accountLimitReport(&report)
	if report.EntryGate != digest || report.AccountLimits == nil || report.AccountLimits.Pools[0].MaxIPs != 4 {
		t.Fatal("missing negotiated feedback")
	}
	report.SharedUsage = []spec.SharedSample{{SharedLease: spec.SharedLease{ID: "budget"}}}
	var reply spec.Reply
	if e := n.sendReport(t.Context(), report, &reply); e != nil {
		t.Fatal(e)
	}
	if attempts.Load() != 2 {
		t.Fatal("expected one downgrade retry")
	}
	n.features = reply.Features
	if err := n.admissionReply(spec.Reply{EntryGate: &spec.EntryGate{}}); err != nil {
		t.Fatal(err)
	}
	if err := n.accountLimitReply(reply); err != nil {
		t.Fatal(err)
	}
	if n.entryDigest != digest || len(n.accountLimits) != 1 || n.accountLimits[0].MaxIPs != 4 {
		t.Fatal("downgrade widened admission")
	}
	var legacy spec.Report
	n.admissionReport(&legacy)
	n.accountLimitReport(&legacy)
	if legacy.EntryGate != "" || legacy.SharedUsage != nil || legacy.AccountLimits.Pools[0].MaxIPs != 0 {
		t.Fatal("strict legacy extensions")
	}
	replacement := []spec.Listener{{ID: "l", Role: "entry"}}
	if n.compatibleAdmission(replacement) || !n.compatibleAdmission(nil) {
		t.Fatal("legacy widened an active listener or blocked shutdown")
	}
	n.features = []string{spec.SharedFeature, spec.EntryGateFeature, spec.AccountSessionFeature, spec.AccountLimitFeature}
	if !n.compatibleAdmission(replacement) {
		t.Fatal("fully negotiated policy blocked")
	}
	var restored spec.Report
	n.admissionReport(&restored)
	n.accountLimitReport(&restored)
	if restored.EntryGate != digest || restored.AccountLimits.Pools[0].MaxConnections != 6 {
		t.Fatal("durable state was lost")
	}
}

func TestCommunicationFilterAndSelfTargetDowngrade(t *testing.T) {
	n := Node{}
	limits := &spec.LimitReport{HTTPDenied: 3, TLSDenied: 4, SOCKSDenied: 5, Unclassified: 6, NIC: &spec.NICLimitReport{}, Entries: []spec.LimitUsage{{Bonus: &spec.BonusReport{}}}}
	legacy := n.compatibleLimits(limits)
	if legacy.HTTPDenied+legacy.TLSDenied+legacy.SOCKSDenied+legacy.Unclassified != 0 || legacy.Entries[0].Bonus != nil || legacy.NIC != nil {
		t.Fatal("unexpected limits extension on legacy wire")
	}
	n.applied.Listeners = []spec.Listener{{ID: "protected", NodeLimits: &spec.NodeLimits{BlockHTTP: true}, SelfTargets: &spec.SelfDialPolicy{}}}
	replacement := []spec.Listener{{ID: "protected"}}
	for _, features := range [][]string{nil, {spec.FilterFeature}, {spec.SelfTargetFeature}} {
		n.features = features
		if n.compatibleAdmission(replacement) || !n.compatibleAdmission(nil) {
			t.Fatal("downgrade widened filters or removed target scope", features)
		}
	}
	n.features = []string{spec.FilterFeature, spec.SelfTargetFeature, spec.NICLimitFeature, spec.BonusFeature}
	restored := n.compatibleLimits(limits)
	if restored.HTTPDenied+restored.TLSDenied+restored.SOCKSDenied+restored.Unclassified != 18 || restored.Entries[0].Bonus == nil || restored.NIC == nil || !n.compatibleAdmission(replacement) {
		t.Fatal("failed to renegotiate original restrictions")
	}
}
