//go:build linux && hopaxis_isolated

package control

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Exercise real Nodes over loopback in a networkless container. Only provider
// accounting is simulated, via the same correction API an operator would use.
func TestNativeExitDelivery(t *testing.T) {
	l := newPathLab(t, "front", "a", "b")
	l.ready(spec.NativeExitFeature)
	admin := testConsole(t, l.s).login(t)
	l.c.ExitGroups = []spec.ExitGroup{{ID: "exits", Name: "IX", Nodes: []string{"a", "b"}}}
	l.c.Templates = []spec.Template{{ID: "tcpudp", Name: "Native", Driver: "native", Protocol: "both", Paths: []spec.Path{{Entry: "front"}}, Allow: []string{"127.0.0.1"}, ExitGroup: "exits", Policy: &spec.ExitPolicy{Strategy: "failover", RetrySeconds: 2, DialTimeoutMS: 500, ProbeSeconds: 5, ProbeFailures: 1, ProbeSuccesses: 2}, Meter: true}}
	l.c.Services = []spec.Service{{ID: "service", TemplateID: "tcpudp", Target: l.target}}
	st := l.apply()
	r := st.Plan.Routes[0]
	for _, listener := range st.Plan.Listeners {
		if listener.Native == nil || len(listener.Native.Checks) != 0 || listener.Tunnel != nil {
			t.Fatal("incorrect or sensitive plan")
		}
	}
	branch := func(want int) {
		t.Helper()
		last := time.Time{}
		l.wait("selected exit", func(st spec.State) bool {
			for _, n := range st.Nodes {
				if n.ID == "front" && len(n.Exits) == 1 && n.Exits[0].Branch == want {
					t.Logf("entry=%s -> %s", r.Endpoint, r.Exits[want].NodeID)
					return true
				}
			}
			if time.Since(last) > time.Second {
				l.transfer(r.Endpoint, true)
				last = time.Now()
			}
			return false
		})
	}
	l.transfer(r.Endpoint, true)
	branch(0)
	l.stop["a"]()
	l.transfer(r.Endpoint, true)
	branch(1)
	l.start("a")
	time.Sleep(3 * time.Second)
	l.transfer(r.Endpoint, true)
	branch(0)
	live, e := admissionDial("tcp", r.Endpoint, "")
	settlementCheck(t, e)
	defer live.Close()
	if !admissionEcho(live, 32) {
		t.Fatal("initial TCP")
	}
	bill := func(id string, percent uint64) {
		t.Helper()
		data, _ := admin.call(t, "GET /dispatch-quota", "", 200)
		for _, v := range accessRead[[]dispatchReport](t, data) {
			if v.Node != id {
				continue
			}
			if !v.Enabled {
				rule := dispatchRule{Node: id, Direction: "both", Cycle: "monthly", WarnThreshold: 75, Threshold: 90, StopThreshold: 98, QuotaBytes: 1000000000000, ResetDay: 1, Enabled: true}
				raw, _ := admin.call(t, "POST /dispatch-quota", requestJSON(t, rule), 200)
				v.dispatchRule = accessRead[dispatchRule](t, raw)
				v.Start, _ = v.window(time.Now())
			}
			cmd := map[string]any{"node": id, "version": v.Version, "start": v.Start, "raw": v.Raw, "correct": percent * 10000000000, "key": identity.Random(), "reason": "isolated billing", "confirm": true}
			admin.call(t, "POST /dispatch-quota/correct", requestJSON(t, cmd), 200)
			t.Logf("bill %s %d%%", id, percent)
			return
		}
		t.Fatal("missing exit")
	}
	bill("a", 90)
	branch(1)
	l.transfer(r.Endpoint, true)
	if !admissionEcho(live, 32) {
		t.Fatal("soft threshold killed live TCP")
	}
	bill("a", 98)
	l.wait("hard stop", func(st spec.State) bool { return !admissionEcho(live, 32) })
	l.transfer(r.Endpoint, true)
	bill("b", 90)
	l.wait("both excluded", func(st spec.State) bool { return !admissionOnce("tcp", r.Endpoint, "", 32) })
	l.transfer(r.Endpoint, false)
	l.stop["front"]()
	l.start("front")
	time.Sleep(2 * time.Second)
	l.transfer(r.Endpoint, false)
	bill("a", 40)
	l.wait("quota correction", func(st spec.State) bool { return admissionOnce("tcp", r.Endpoint, "", 32) })
	l.transfer(r.Endpoint, true)
	branch(0)
	// Isolate a downstream-only outage. The entries can still reach both IXs.
	tcp, e := net.Listen("tcp4", "127.0.0.1:0")
	settlementCheck(t, e)
	addr := tcp.Addr().String()
	settlementCheck(t, tcp.Close())
	l.c.Services[0].Target = addr
	l.c.Templates[0].Protocol = "tcp"
	broken := l.apply().Plan.Routes[0]
	l.wait("both IXs detected unreachable destination", func(st spec.State) bool {
		var failures int
		for _, n := range st.Nodes {
			for _, v := range n.Exits {
				if v.State == spec.NativeTCPDown {
					failures++
				}
			}
		}
		return failures == 2
	})
	l.wait("entry received withdrawals", func(st spec.State) bool {
		l.s.mu.Lock()
		defer l.s.mu.Unlock()
		h := l.s.heartbeat
		return h != nil && len(h.nativeDown["a"]) > 0 && len(h.nativeDown["b"]) > 0
	})
	recovered, e := net.Listen("tcp4", addr)
	settlementCheck(t, e)
	defer recovered.Close()
	go func() {
		for {
			conn, e := recovered.Accept()
			if e != nil {
				return
			}
			go func() { defer conn.Close(); _, _ = io.Copy(conn, conn) }()
		}
	}()
	l.wait("TCP probes recovered", func(st spec.State) bool {
		for _, n := range st.Nodes {
			for _, v := range n.Exits {
				if v.State == spec.NativeTCPDown {
					return false
				}
			}
		}
		return admissionOnce("tcp", broken.Endpoint, "", 32)
	})
	t.Log("destination-only failure and recovery checked from both IXs")
}

// Simulate a forwarding-only supplier with a plain TCP/UDP port. No
// enrollment, control connection or check credentials on that endpoint.
func TestVendorExitDelivery(t *testing.T) {
	l := newPathLab(t, "front", "managed")
	l.ready(spec.VendorExitFeature)
	bare, err := driver.New(driver.Options{DataDir: t.TempDir()})
	settlementCheck(t, err)
	defer bare.Close()
	settlementCheck(t, bare.Apply(t.Context(), []spec.Listener{{ID: "bare", NodeID: "external", Role: "entry", ServiceID: "bare", Bind: "127.0.0.1", Port: 24990, Driver: "native", Protocol: "both", Allow: []string{"127.0.0.1/32"}, Target: l.target}}))
	l.c.Mappings = []spec.Mapping{{ID: "port", Pool: "supplier", Name: "IX port", Endpoint: "127.0.0.1:24990", Target: l.target, Protocol: "both", Confirmed: true, Sources: []string{"front"}}}
	l.c.ExitGroups = []spec.ExitGroup{{ID: "mixed", Name: "Mixed", Nodes: []string{"@supplier", "managed"}}}
	l.c.Templates = []spec.Template{{ID: "ix", Name: "IX", Driver: "native", Protocol: "both", Paths: []spec.Path{{Entry: "front"}}, Allow: []string{"127.0.0.1"}, ExitGroup: "mixed", Policy: &spec.ExitPolicy{Strategy: "failover"}, Meter: true}}
	l.c.Services = []spec.Service{{ID: "business", TemplateID: "ix", Target: l.target}}
	st := l.apply()
	if len(st.Plan.Listeners) != 2 || len(st.Nodes) != 2 {
		t.Fatal("unexpected supplier listener or Node")
	}
	r := st.Plan.Routes[0]
	admin := testConsole(t, l.s).login(t)
	admin.call(t, "POST /dispatch-quota", requestJSON(t, dispatchRule{Node: "@supplier", Enabled: true, Direction: "both", QuotaBytes: 5120, Threshold: 80, Cycle: "monthly", ResetDay: 1}), 200)
	l.transfer(r.Endpoint, true)
	l.wait("supplier traffic", func(st spec.State) bool {
		raw, _ := admin.call(t, "GET /dispatch-quota", "", 200)
		for _, d := range accessRead[[]dispatchReport](t, raw) {
			if d.Node == "@supplier" && d.Excluded && d.Raw == 4096 {
				return true
			}
		}
		return false
	})
	// Empty TCP connections select the current branch without adding bytes.
	l.wait("supplier exclusion", func(st spec.State) bool {
		for _, n := range st.Nodes {
			if n.ID == "front" && len(n.Exits) > 0 && n.Exits[0].Branch == 1 {
				return true
			}
		}
		if c, e := net.DialTimeout("tcp4", r.Endpoint, time.Second); e == nil {
			c.Close()
		}
		return false
	})
	l.transfer(r.Endpoint, true)
	l.wait("managed backup and single customer charge", func(st spec.State) bool {
		var billed, provider uint64
		for _, u := range st.Usage {
			if u.ServiceID == "business" && u.Role == "entry" {
				billed += u.RX + u.TX
			}
			if u.ListenerID == "vendor/@supplier" {
				provider += u.RX + u.TX
			}
		}
		if billed > 8192 || provider > 4096 {
			t.Fatalf("unexpected billing customer=%d vendor=%d", billed, provider)
		}
		for _, n := range st.Nodes {
			if n.ID == "front" && len(n.Exits) > 0 && n.Exits[0].Branch == 1 && billed == 8192 && provider == 4096 {
				return true
			}
		}
		return false
	})
	t.Log("TCP+UDP: customer=8192 supplier=4096. Traffic shifted to managed IX at 80%.")
}
