package node

import (
	"context"
	"errors"
	"io"
	"net"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func meterNode(t *testing.T, dir string) *Node {
	t.Helper()
	db, err := persist.Open(dir, "node", nodeSchema)
	if err != nil {
		t.Fatal(err)
	}
	d, err := driver.New(driver.Options{DataDir: dir})
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	n := &Node{o: Options{ID: "a"}, db: db, driver: d}
	t.Cleanup(func() {
		d.Close()
		if n.db != nil {
			n.db.Close()
		}
	})
	return n
}

func meterBatch(t *testing.T, n *Node) *spec.Batch {
	t.Helper()
	b, err := n.batch()
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func ackBatch(t *testing.T, n *Node) {
	t.Helper()
	if _, e := n.db.Exec("DELETE FROM outbox WHERE seq=1"); e != nil {
		t.Fatal(e)
	}
}
func hostCounters(rx, tx uint64) map[string]point {
	return map[string]point{"wan": {ID: "wan", Role: "host", RX: rx, TX: tx}, "lan": {ID: "lan", Role: "host", RX: 4, TX: 8}}
}
func TestKernelCounters(t *testing.T) {
	raw := "Inter-| Receive | Transmit\nlo: 100 1 0 0 0 0 0 0 120 1 0 0 0 0 0 0\n eth0:1: 110 1 0 0 0 0 0 0 200 1 0 0 0 0 0 0\n"
	v, err := parseNetwork(raw)
	if err != nil || len(v) != 1 || v["eth0:1"].RX != 110 || v["eth0:1"].TX != 200 {
		t.Fatal(v, err)
	}
	for _, bad := range []string{"eth0: 2 3", strings.Replace(raw, "110", "abc", 1)} {
		if _, err := parseNetwork(bad); err == nil {
			t.Fatal("accepted invalid counters")
		}
	}
}

func TestMeterRestartUnackedGapReset(t *testing.T) {
	now := time.Date(2026, 1, 31, 23, 59, 0, 0, time.UTC)
	dir := t.TempDir()
	n := meterNode(t, dir)
	n.interfaces = []string{"wan"}
	add := func(at time.Time, rx, tx uint64) {
		t.Helper()
		if err := n.sampleAt(at, hostCounters(rx, tx), nil); err != nil {
			t.Fatal(err)
		}
	}
	add(now, 500, 900)
	if got := meterBatch(t, n); got != nil {
		t.Fatal("pre-existing traffic counted", got)
	}
	add(now.Add(5*time.Second), 550, 1000)
	if n.meter.rx != 10 || n.meter.tx != 20 || !reflect.DeepEqual(n.meter.names, []string{"lan", "wan"}) {
		t.Fatal(n.meter)
	}
	first := meterBatch(t, n)
	if first == nil || len(first.Usage) != 1 || first.Usage[0].RX != 50 || first.Usage[0].TX != 100 || first.Usage[0].Day != "2026-01-31" {
		t.Fatal(first)
	}
	add(now.Add(10*time.Second), 570, 1040)
	if err := n.db.Close(); err != nil {
		t.Fatal(err)
	}
	n.db = nil
	n = meterNode(t, dir)
	n.interfaces = []string{"wan"}
	if err := persist.Load(n.db, "baselines", &n.meter.previous); err != nil {
		t.Fatal(err)
	}
	add(now.Add(2*time.Minute), 630, 1120)
	if b := meterBatch(t, n); !reflect.DeepEqual(first, b) {
		t.Fatal("replay changed", b)
	}
	ackBatch(t, n)
	second := meterBatch(t, n)
	if second == nil || first.ID == second.ID || len(second.Usage) != 2 {
		t.Fatal(second)
	}
	a, b := second.Usage[0], second.Usage[1]
	if a.Day != "2026-01-31" || a.RX != 20 || a.TX != 40 || a.Incomplete || b.Day != "2026-02-01" || b.RX != 60 || b.TX != 80 || !b.Incomplete {
		t.Fatal(a, b)
	}
	ackBatch(t, n)
	add(now.Add(3*time.Minute), 2, 1130)
	reset := meterBatch(t, n)
	if reset == nil || !reset.Usage[0].Incomplete || reset.Usage[0].RX != 0 || reset.Usage[0].TX != 10 {
		t.Fatal(reset)
	}
	ackBatch(t, n)
	add(now.Add(4*time.Minute), 2, 1130)
	if meterBatch(t, n) != nil {
		t.Fatal("idle duplicate")
	}
}

func TestRetiredListenerKeepsOwnerWhenNetworkUnavailable(t *testing.T) {
	n := meterNode(t, t.TempDir())
	t0 := time.Now().UTC()
	if e := n.sampleAt(t0, nil, nil); e != nil || meterBatch(t, n) != nil {
		t.Fatal("empty network", e)
	}
	n.interfaces = []string{"missing"}
	if e := n.sampleAt(t0, nil, nil); e == nil || !strings.Contains(e.Error(), "missing") {
		t.Fatal("missing NIC", e)
	}
	echo, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer echo.Close()
	go func() {
		c, e := echo.Accept()
		if e != nil {
			return
		}
		defer c.Close()
		_, _ = io.Copy(c, c)
	}()
	free, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	port := free.Addr().(*net.TCPAddr).Port
	free.Close()
	l := spec.Listener{ID: "listener", NodeID: "a", ServiceID: "original", Role: "entry", Bind: "127.0.0.1", Port: port, Target: echo.Addr().String(), Driver: "native", Protocol: "tcp", Allow: []string{"127.0.0.1"}, Meter: true}
	apply := func() {
		n.applied.Listeners = []spec.Listener{l}
		if e := n.driver.Apply(context.Background(), n.applied.Listeners); e != nil {
			t.Fatal(e)
		}
	}
	apply()
	missing := errors.New("network down")
	if e := n.sampleAt(t0, nil, missing); !errors.Is(e, missing) {
		t.Fatal(e)
	}
	conn, e := net.DialTimeout("tcp4", "127.0.0.1:"+strconv.Itoa(port), 2*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, e = io.WriteString(conn, "ping"); e != nil {
		t.Fatal(e)
	}
	buf := make([]byte, 4)
	if _, e = io.ReadFull(conn, buf); e != nil || string(buf) != "ping" {
		t.Fatal(e, string(buf))
	}
	conn.Close()
	l.ServiceID = "replacement"
	apply()
	if e := n.sampleAt(t0.Add(time.Second), nil, missing); !errors.Is(e, missing) {
		t.Fatal(e)
	}
	batch := meterBatch(t, n)
	if batch == nil || len(batch.Usage) != 2 {
		t.Fatal(batch)
	}
	for _, u := range batch.Usage {
		expected := uint64(0)
		if u.ServiceID == "original" {
			expected = 4
		} else if u.ServiceID != "replacement" {
			t.Fatal(u)
		}
		if u.Role != "entry" || u.RX != expected || u.TX != expected {
			t.Fatal(u)
		}
	}
}

func TestFailedSampleAndDamagedOutbox(t *testing.T) {
	n := meterNode(t, t.TempDir())
	t0 := time.Now().UTC()
	n.interfaces = []string{"wan"}
	if err := n.sampleAt(t0, hostCounters(10, 20), nil); err != nil {
		t.Fatal(err)
	}
	exec := func(q string) {
		t.Helper()
		if _, e := n.db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	exec("CREATE TRIGGER blocked BEFORE UPDATE ON kv BEGIN SELECT RAISE(ABORT,'test'); END")
	if err := n.sampleAt(t0, hostCounters(25, 50), nil); err == nil {
		t.Fatal("expected db failure")
	}
	if n.meter.previous["host/wan"].RX != 10 || meterBatch(t, n) != nil {
		t.Fatal("partial sample")
	}
	exec("DROP TRIGGER blocked")
	if err := n.sampleAt(t0, hostCounters(25, 50), nil); err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO outbox VALUES(1,'{}')")
	if _, err := n.batch(); err == nil {
		t.Fatal("broken outbox silently accepted")
	}
	ackBatch(t, n)
	b := meterBatch(t, n)
	if b == nil || b.Usage[0].RX != 15 || b.Usage[0].TX != 30 {
		t.Fatal(b)
	}
}

func TestTemporaryNetworkGap(t *testing.T) {
	n := meterNode(t, t.TempDir())
	n.interfaces = []string{"wan"}
	now := time.Now().UTC()
	if e := n.sampleAt(now, hostCounters(10, 20), nil); e != nil {
		t.Fatal(e)
	}
	if e := n.sampleAt(now.Add(time.Second), nil, nil); e == nil {
		t.Fatal("expected missing interface")
	}
	if e := n.sampleAt(now.Add(10*time.Second), hostCounters(45, 81), nil); e != nil {
		t.Fatal(e)
	}
	b := meterBatch(t, n)
	if b == nil || len(b.Usage) != 1 || b.Usage[0].RX != 35 || b.Usage[0].TX != 61 || !b.Usage[0].Incomplete || n.meter.rx != 0 || n.meter.tx != 0 {
		t.Fatal(b, n.meter)
	}
}

func TestBatchPagination(t *testing.T) {
	n := meterNode(t, t.TempDir())
	_, e := n.db.Exec(`WITH RECURSIVE ids(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM ids WHERE i<2003)
 INSERT INTO pending SELECT '2026-01-01','entry','svc',CAST(i AS TEXT),i,0,0 FROM ids`)
	if e != nil {
		t.Fatal(e)
	}
	for _, count := range []int{2000, 3} {
		b := meterBatch(t, n)
		if b == nil || len(b.Usage) != count {
			t.Fatal("unexpected batch size")
		}
		ackBatch(t, n)
	}
	if meterBatch(t, n) != nil {
		t.Fatal("duplicate batch")
	}
}

func TestMeterGapIsLocalToRetiredEpoch(t *testing.T) {
	n := meterNode(t, t.TempDir())
	n.applied.Listeners = []spec.Listener{{ID: "shared", Role: "entry", ServiceID: "new"}}
	at := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	samples := []spec.Counter{
		{ID: "shared", Epoch: "before", Role: "entry", ServiceID: "old", RX: 42, TX: 9, Incomplete: true},
		{ID: "shared", Epoch: "after", Role: "entry", ServiceID: "new", RX: 8, TX: 3},
		{ID: "hop", Epoch: "transit", Role: "transit", RX: 13, TX: 11},
	}
	if err := n.recordSample(at, nil, nil, samples); err != nil {
		t.Fatal(err)
	}
	b := meterBatch(t, n)
	if b == nil || len(b.Usage) != 3 {
		t.Fatal(b)
	}
	for _, u := range b.Usage {
		switch u.ServiceID {
		case "old":
			if !u.Incomplete || u.RX != 42 || u.TX != 9 {
				t.Fatal(u)
			}
		case "new":
			if u.Incomplete || u.RX != 8 || u.TX != 3 {
				t.Fatal(u)
			}
		case "":
			if u.Incomplete || u.Role != "transit" || u.RX != 13 || u.TX != 11 {
				t.Fatal(u)
			}
		default:
			t.Fatal(u)
		}
	}
	ackBatch(t, n)
	if err := n.recordSample(at.Add(time.Second), nil, nil, samples); err != nil || meterBatch(t, n) != nil {
		t.Fatal("repeated sample", err)
	}
}
