package driver

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestManagedNATRules(t *testing.T) {
	for _, tool := range []string{"iptables", "nftables"} {
		c := &config{Listener: spec.Listener{Driver: tool + "-managed", Bind: "192.0.2.1", Port: 1234, Role: "entry", Allow: []string{"192.0.2.2/32"}, Protocol: "both", Target: "203.0.113.5:4040", Meter: true}, address: netip.MustParseAddrPort("192.0.2.1:1234"), servicePorts: [2]int{30001, 30002}}
		set := map[string]*config{"a": c}
		var program string
		if tool == "iptables" {
			q := &iptTable{prefix: "TEST"}
			if len(q.newMeter(set, nil).rules) != 0 {
				t.Fatal("double counted payload")
			}
			for _, table := range []string{"mangle", "nat"} {
				program += q.program(table, "", iptUpdate{set: set})
			}
			if !strings.Contains(program, "--ctorigdstport 1234") || !strings.Contains(program, "--ctstate DNAT") {
				t.Fatal(program)
			}
		} else {
			q := &natTable{name: "TEST"}
			var meters natMeters
			program, meters = q.program(set, nil)
			if len(meters) > 0 || !strings.Contains(program, "ct original proto-dst 1234") {
				t.Fatal(program)
			}
		}
		if strings.Contains(program, "203.0.113.5") || !strings.Contains(program, "192.0.2.1:30001") || !strings.Contains(program, "192.0.2.1:30002") || !strings.Contains(program, "192.0.2.2/32") {
			t.Fatal(program)
		}
		m := &Manager{}
		if _, e := m.prepare(c.Listener); e == nil {
			t.Fatal("accepted without local authorization")
		}
	}
}

func TestIsolatedManagedNAT(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_ISOLATED_NAT") != "yes" {
		t.Skip("isolated Linux test network only")
	}
	me, tool := os.Getenv("NAT_ADDR"), os.Getenv("NAT_DRIVER")
	id := tool + "-managed"
	if tool != "iptables" && tool != "nftables" {
		t.Fatal("missing NAT engine")
	}
	addr := me + ":24691"
	blocked := func(network, endpoint string) {
		conn, err := net.DialTimeout(network, endpoint, 450*time.Millisecond)
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(450 * time.Millisecond))
		if roundtrip(conn, []byte("guard")) == nil {
			t.Fatal("unguarded entry", network, endpoint)
		}
	}
	switch os.Getenv("NAT_ROLE") {
	case "nat":
		db, e := persist.Open(t.TempDir(), "node", "")
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { db.Close() })
		m := manager(t, Options{EnableNFT: tool == "nftables", EnableIPTables: tool == "iptables", LimitDB: db.DB})
		if !slices.Contains(m.Capabilities(), id) {
			t.Fatal("missing", id)
		}
		l := spec.Listener{ID: "managed", ServiceID: "s", Role: "entry", Driver: id, Bind: me, Port: 24691, Protocol: "both",
			Target: os.Getenv("NAT_ECHO") + ":23451", Allow: []string{os.Getenv("NAT_CLIENT") + "/32"},
			Meter: true, UpMbps: 8, DownMbps: 8, Limits: &spec.ServiceLimits{QuotaBytes: 4096, Direction: "total", MaxConnections: 5}}
		apply(t, m, l)
		m.SetAccountLimits([]spec.AccountLimit{{Pool: "client", Entries: []string{l.ID}, BytesPerSecond: 125000}})
		gate := func() [2]int { m.mu.Lock(); defer m.mu.Unlock(); return m.running[l.ID].cfg.servicePorts }
		q := gate()
		apply(t, m, l)
		if gate() != q || q[0] == 0 || q[1] == 0 {
			t.Fatal("unstable gate")
		}
		if err := os.WriteFile("/tmp/nat-ready", []byte(fmt.Sprintf("%d %d", q[0], q[1])), 0600); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { _, e := os.Stat("/tmp/nat-stop"); return e == nil }, 24*time.Second)
		stats := m.Stats()
		if len(stats) != 1 || stats[0].RX != 2048 || stats[0].TX != 2048 || stats[0].Incomplete {
			t.Fatal(stats)
		}
		if v := m.LimitReport().Entries[0]; v.UsedBytes != 4096 || v.Paused != "quota" {
			t.Fatal(v)
		}
		if v := m.AccountLimitReport().Pools[0]; v.Bytes != 4096 {
			t.Fatal(v)
		}
		if e := m.Health(); e != nil {
			t.Fatal(e)
		}
		t.Log(tool, stats)
		apply(t, m)
		if tool == "iptables" {
			for _, tbl := range []string{"mangle", "nat"} {
				if out, e := m.ipt.inspect(tbl); out != "" || e != nil {
					t.Fatal(out, e)
				}
			}
		} else {
			if out, e := m.nft.run(t.Context(), "", "list", "tables"); e != nil || strings.Contains(string(out), m.nft.name) {
				t.Fatal(string(out), e)
			}
		}
	case "deny":
		blocked("tcp", addr)
		blocked("udp", addr)
	case "allow":
		for _, proto := range []string{"tcp", "udp"} {
			private := os.Getenv("NAT_PRIVATE_" + strings.ToUpper(proto))
			if private == "" {
				t.Fatal("missing gate port")
			}
			blocked(proto, me+":"+private)
		}
		ping(t, addr, 1024)
		blocked("tcp", addr)
		blocked("udp", addr)
	default:
		t.Fatal("unexpected role")
	}
}
