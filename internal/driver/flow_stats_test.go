package driver

import (
	"bytes"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"testing"
	"time"
)

func TestFlowReportNativeAndAccess(t *testing.T) {
	for _, meter := range []bool{false, true} {
		m := manager(t, Options{})
		l := rule(t, "edge", echo(t))
		l.Meter = meter
		apply(t, m, l)
		a := spec.Assignment{Generation: 7, Listeners: []spec.Listener{l}}
		req := &spec.FlowRequest{Generation: 7, Listeners: []string{"edge"}, Until: time.Now().Unix() + 30}
		m.FocusFlows(req)
		for i, network := range []string{"tcp", "udp"} {
			c := dial(t, network, endpoint(l))
			body := bytes.Repeat([]byte("data"), 250)
			if err := roundtrip(c, body); err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool {
				r := m.FlowReport(a, time.Now())
				if r == nil || r.Capture != nil || len(r.Rows) != 2 {
					return false
				}
				v := r.Rows[i]
				return v.Network == network && v.Ready == 1 && v.Active == 1 && v.FirstUS > 0 && v.Up == 1000 && v.Down == 1000 && (i == 0 || v.DownPackets == 1 && v.UpPackets == 1)
			}, time.Second)
			c.Close()
		}
		l.Allow = []string{"192.0.2.1/32"}
		apply(t, m, l)
		denied := func() {
			c := dial(t, "tcp", endpoint(l))
			defer c.Close()
			if roundtrip(c, []byte("blocked")) == nil {
				t.Fatal("unexpected admission")
			}
		}
		denied()
		r := m.FlowReport(a, time.Now())
		if r.Capture != nil || r.Rows[0].ACL != 1 || r.Rows[0].LastError != "acl" {
			t.Fatal(r)
		}
		req.Ticket = "temporary"
		m.FocusFlows(req)
		denied()
		r = m.FlowReport(a, time.Now())
		if r.Capture == nil || r.Capture.IP != "127.0.0.1" || r.Rows[0].ACL != 2 || r.Rows[0].Ready != 0 {
			t.Fatal(r)
		}
		other := a
		other.Generation++
		if report := m.FlowReport(other, time.Now()); report != nil && report.Capture != nil {
			t.Fatal("capture survived generation change")
		}
		m.FocusFlows(nil)
		if r = m.FlowReport(a, time.Now()); r != nil && r.Capture != nil {
			t.Fatal("revoked capture")
		}
	}
}
func TestFlowQuietAndFailures(t *testing.T) {
	m := manager(t, Options{})
	l := rule(t, "broken", "127.0.0.1:1")
	apply(t, m, l)
	c := dial(t, "tcp", endpoint(l))
	if roundtrip(c, []byte("test")) == nil {
		t.Fatal("unexpected data")
	}
	c.Close()
	a := spec.Assignment{Listeners: []spec.Listener{l}}
	r := m.FlowReport(a, time.Now())
	if r == nil || r.Runtime == nil || r.Runtime.Goroutines == 0 || len(r.Rows) != 1 || r.Rows[0].Dial != 1 || r.Rows[0].Ready != 0 {
		t.Fatal(r)
	}
}
