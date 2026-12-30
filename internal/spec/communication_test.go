package spec

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestCommunicationPolicyBounds(t *testing.T) {
	for _, v := range []struct {
		mode                      string
		heart, idle, meter, usage int
	}{
		{"adaptive", 5, 10, 30, 60}, {"balanced", 5, 5, 30, 60}, {"save", 10, 10, 60, 60}, {"realtime", 2, 2, 10, 30}, {"legacy", 2, 2, 10, 30},
	} {
		p, err := (CommunicationPolicy{Mode: v.mode, Heartbeat: 500}).Resolve()
		if err != nil || p.Heartbeat != v.heart || p.Idle != v.idle || p.Meter != v.meter || p.Usage != v.usage || p.Inventory != 600 || p.Reconcile != 300 {
			t.Fatal(p, err)
		}
	}
	p, _ := (CommunicationPolicy{Mode: "adaptive"}).Resolve()
	p.Mode = "custom"
	if _, err := p.Resolve(); err != nil {
		t.Fatal(err)
	}
	for _, makeBad := range []func(*CommunicationPolicy){
		func(p *CommunicationPolicy) { p.Mode = "invalid" }, func(p *CommunicationPolicy) { p.Idle = 11 }, func(p *CommunicationPolicy) { p.Idle = p.Heartbeat - 1 },
		func(p *CommunicationPolicy) { p.Meter = 0 }, func(p *CommunicationPolicy) { p.Inventory = 601 }, func(p *CommunicationPolicy) { p.IdleUsage = 301 },
		func(p *CommunicationPolicy) { p.Heartbeat = 1 }, func(p *CommunicationPolicy) { p.Resources = 61 }, func(p *CommunicationPolicy) { p.Reconcile = 301 },
	} {
		bad := p
		makeBad(&bad)
		if _, err := bad.Resolve(); err == nil {
			t.Fatalf("accepted %#v", bad)
		}
	}
}
func TestCommunicationBatchRoundTrip(t *testing.T) {
	original := Batch{ID: "fixed-batch-id", Usage: []Usage{
		{NodeID: "n1", Day: "2026-12-31", Role: "entry", ServiceID: "s", ListenerID: "old", RX: 12, TX: 1 << 58},
		{NodeID: "n1", Day: "2027-01-01", Role: "host", ListenerID: "wan", TX: 1 << 54, Incomplete: true},
		{NodeID: "n1", Day: "2027-01-01", Role: "transit", ServiceID: "replacement", ListenerID: "new"},
	}}
	wire, _ := json.Marshal(CompactUsage(&original))
	var delta UsageDelta
	if err := json.Unmarshal(wire, &delta); err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(delta.Expand("n1"))
	want, _ := json.Marshal(original)
	if !bytes.Equal(got, want) {
		t.Fatalf("outbox digest changed: %s", got)
	}
	if bytes.Contains(wire, []byte("node_id")) || bytes.Contains(wire, []byte("n1")) {
		t.Fatal("repeated node identity")
	}
}
func TestCommunicationReuseExcludesSensitiveReplies(t *testing.T) {
	original := Reply{Features: []string{"x"}, Interfaces: []string{"eth0"}, Target: &Assignment{Generation: 2},
		Sources: &SourcePolicy{Ticket: "must-not-reuse"}, Maintenance: &Maintenance{ID: "task"}, Ack: "acked",
		ProbeAck: "probe", AccountLimits: []AccountLimit{{Pool: "pool"}}}
	var decoded Reply
	decoded.SetStable(original.Stable())
	if decoded.Sources != nil || decoded.Ack != "" || decoded.ProbeAck != "" || decoded.Target != nil || decoded.AccountLimits != nil || decoded.Maintenance != nil {
		t.Fatal("stale command was retained")
	}
	if decoded.Stable().Digest() != original.Stable().Digest() {
		t.Fatal("inconsistent reply baseline")
	}
	decoded.Interfaces = nil
	if decoded.Stable().Digest() == original.Stable().Digest() {
		t.Fatal("explicit clear ignored")
	}
}
