package driver

import (
	"net"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestConnectionAuditOptInAndSwitch(t *testing.T) {
	front, a, b := nativeFixture(t, "failover")
	m, x, y := manager(t, Options{}), manager(t, Options{}), manager(t, Options{})
	apply(t, x, a)
	apply(t, y, b)
	if e := m.Apply(AuditRevision(t.Context(), 8), []spec.Listener{front}); e != nil {
		t.Fatal(e)
	}
	received := make(chan spec.ConnectionEvent, 32)
	send := func(e spec.ConnectionEvent) { received <- e }
	m.RecordConnections(time.Now().Add(-time.Second), send)
	ping(t, endpoint(front), 64)
	select {
	case <-received:
		t.Fatal("expired collection lease")
	default:
	}
	m.RecordConnections(time.Now().Add(time.Minute), send)
	m.SetBlockedRelays([]string{a.ID})
	conn := dial(t, "tcp", endpoint(front))
	if err := roundtrip(conn, []byte("no payload stored")); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	var start spec.ConnectionEvent
	for {
		select {
		case e := <-received:
			if e.Revision != 8 || e.Branch != b.ID || e.Peer == "" || e.Remote != endpoint(b) {
				t.Fatal(e)
			}
			if e.Phase == "open" {
				start = e
				continue
			}
			if e.Phase != "closed" || start.Session != e.Session || e.Up != 17 || e.Down != 17 || e.Last == 0 {
				t.Fatal(e)
			}
			goto denial
		case <-time.After(2 * time.Second):
			t.Fatal("missing audit receipt")
		}
	}
denial:
	front.Allow = []string{"192.0.2.2/32"}
	apply(t, m, front)
	c, e := net.DialTimeout("tcp", endpoint(front), time.Second)
	if e != nil {
		t.Fatal(e)
	}
	c.Close()
	select {
	case e := <-received:
		if e.Phase != "denied" {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("ACL denial not captured")
	}
}
