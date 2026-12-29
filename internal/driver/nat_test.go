package driver

import (
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestNATRejectsUnsupported(t *testing.T) {
	m := &Manager{nft: &natTable{}}
	s := rule(t, "nat", "192.0.2.1:80")
	s.Driver = "nftables"
	s.Meter = false
	for _, bind := range []string{"0.0.0.0", "::1", "127.0.0.1"} {
		s.Bind = bind
		if _, err := m.prepare(s); err == nil {
			t.Fatal(bind)
		}
	}
}

// The following integration cases are run by testdata/linux.sh in dedicated
// containers. No netfilter changes are made by a normal go test invocation.
func TestIsolatedNAT(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_ISOLATED_NAT") != "yes" {
		t.Skip("requires isolated test network")
	}
	me := os.Getenv("NAT_ADDR")
	switch os.Getenv("NAT_ROLE") {
	case "echo":
		tcp, err := net.ListenTCP("tcp4", &net.TCPAddr{Port: 23451})
		if err != nil {
			t.Fatal(err)
		}
		defer tcp.Close()
		udp, err := net.ListenUDP("udp4", &net.UDPAddr{Port: 23451})
		if err != nil {
			t.Fatal(err)
		}
		defer udp.Close()
		go func() {
			for {
				c, err := tcp.AcceptTCP()
				if err != nil {
					return
				}
				go func() {
					defer c.Close()
					b := make([]byte, 4096)
					n, err := c.Read(b)
					if err == nil {
						_, _ = c.Write(b[:n])
					}
				}()
			}
		}()
		b := make([]byte, 4096)
		for {
			n, peer, err := udp.ReadFromUDP(b)
			if err != nil {
				t.Fatal(err)
			}
			if n == 512 && b[0] == 0x71 {
				n = 97
			}
			_, _ = udp.WriteToUDP(b[:n], peer)
		}
	case "nat":
		ipt := os.Getenv("NAT_DRIVER") == "iptables"
		m := manager(t, Options{EnableNFT: !ipt, EnableIPTables: ipt})
		engine := "nftables"
		if ipt {
			engine = "iptables"
		}
		listener := spec.Listener{
			ID: "test", ServiceID: "entry-service", Role: "entry", Driver: engine, Bind: me, Port: 24681, Protocol: "both",
			Target: os.Getenv("NAT_ECHO") + ":23451", Allow: []string{os.Getenv("NAT_CLIENT") + "/32"},
		}
		for _, change := range []func(*spec.Listener){
			func(s *spec.Listener) { s.Target = "example.com:80" },
			func(s *spec.Listener) { s.Target = me + ":80" },
			func(s *spec.Listener) {
				s.Meter = true
				s.Limits = &spec.ServiceLimits{QuotaBytes: 50000}
			},
			func(s *spec.Listener) { s.UpMbps = 10 },
			func(s *spec.Listener) { s.NodeDownMbps = 1 },
		} {
			invalid := listener
			change(&invalid)
			if m.Apply(t.Context(), []spec.Listener{invalid}) == nil {
				t.Fatal("accepted unsupported NAT settings")
			}
		}
		apply(t, m, listener)
		if len(m.Stats()) != 0 {
			t.Fatal("NAT counted an unmetered listener")
		}
		capability := "nft-meter-v1"
		if ipt {
			capability = "ipt-meter-v1"
		}
		if !slices.Contains(m.Capabilities(), capability) {
			t.Fatal("missing", capability)
		}
		listener.Meter = true
		second := listener
		second.ID, second.Port, second.Protocol = "udp", 24682, "udp"
		second.Role, second.ServiceID = "transit", ""
		apply(t, m, listener, second)
		if ipt {
			breakIPTMeter(t, m)
		} else if _, err := m.nft.run(t.Context(), "", "delete", "table", "ip", m.nft.name); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { return m.Health() == nil }, 6*time.Second)
		if err := os.WriteFile("/tmp/nat-ready", []byte("ready"), 0600); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { _, err := os.Stat("/tmp/nat-stop"); return err == nil }, 30*time.Second)
		counts := m.Stats()
		if len(counts) != 2 || counts[0].ID != "test" || counts[0].RX <= 2048 || counts[0].TX <= 2048 || counts[1].ID != "udp" || counts[1].RX != 6*(512+28) || counts[1].TX != 6*(97+28) {
			t.Fatalf("NAT per packet direction or attribution: %+v, health %v", counts, m.Health())
		}
		if counts[0].Role != "entry" || counts[0].ServiceID != listener.ServiceID || counts[1].Role != "transit" || counts[1].ServiceID != "" {
			t.Fatal("shared transit attributed to an entry", counts)
		}
		if !slices.Equal(counts, m.Stats()) {
			t.Fatal("double counted repeated sample")
		}
		if err := m.Health(); err != nil {
			t.Fatal("packet counts caused drift", err)
		}
		if !counts[0].Incomplete || !counts[1].Incomplete {
			t.Fatal("rule drift not marked incomplete", counts)
		}
		if ipt {
			checkIPTMeterRollback(t, m, listener)
		} else {
			checkMeterRollback(t, m, listener)
		}
		if !slices.Equal(counts, m.Stats()) {
			t.Fatal("rollback lost or duplicated bytes")
		}
		apply(t, m, listener)
		got := m.Stats()
		if len(got) != 2 || got[0] != counts[1] || got[1] != counts[0] {
			t.Fatal("counter retirement or continuity", got)
		}
		listener.Meter = false
		apply(t, m, listener)
		if again := m.Stats(); !slices.Equal(got, again) {
			t.Fatal("lost final meter", again)
		}
		t.Logf("%s metered both transports and isolated repeated UDP: %+v", engine, counts)
		apply(t, m)
		if ipt {
			checkIPTMeterClose(t, m, listener)
			for _, table := range []string{"mangle", "nat"} {
				if b, e := m.ipt.inspect(table); e != nil || b != "" {
					t.Fatal("iptables left managed chains", b, e)
				}
			}
			return
		}
		tables, err := m.nft.run(t.Context(), "", "list", "tables")
		if err != nil || strings.Contains(string(tables), m.nft.name) {
			t.Fatal("NAT teardown", err, string(tables))
		}
	case "allow":
		ping(t, me+":24681", 1024)
		c := dial(t, "udp", me+":24682")
		defer c.Close()
		var payload [512]byte
		payload[0] = 0x71
		for range 6 {
			if _, err := c.Write(payload[:]); err != nil {
				t.Fatal(err)
			}
			var reply [512]byte
			if n, err := c.Read(reply[:]); err != nil || n != 97 || reply[0] != payload[0] {
				t.Fatal("short echo", n, err)
			}
		}
	case "deny":
		for _, p := range []string{"udp", "tcp"} {
			addr := me + ":24681"
			c, err := net.DialTimeout(p, addr, 350*time.Millisecond)
			if err != nil {
				continue
			}
			_ = c.SetDeadline(time.Now().Add(350 * time.Millisecond))
			if err := roundtrip(c, []byte("source not allowed")); err == nil {
				t.Fatalf("%s: unauthorized packet forwarded", p)
			}
			c.Close()
		}
	default:
		t.Fatal("missing NAT_ROLE")
	}
}
