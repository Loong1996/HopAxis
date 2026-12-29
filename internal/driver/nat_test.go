package driver

import (
	"net"
	"os"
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
			_, _ = udp.WriteToUDP(b[:n], peer)
		}
	case "nat":
		m := manager(t, Options{EnableNFT: true})
		listener := spec.Listener{
			ID: "test", Driver: "nftables", Bind: me, Port: 24681, Protocol: "both",
			Target: os.Getenv("NAT_ECHO") + ":23451", Allow: []string{os.Getenv("NAT_CLIENT") + "/32"},
		}
		for _, change := range []func(*spec.Listener){
			func(s *spec.Listener) { s.Target = "example.com:80" },
			func(s *spec.Listener) { s.Target = me + ":80" },
			func(s *spec.Listener) { s.Meter = true },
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
		if _, err := m.nft.run(t.Context(), "", "delete", "table", "ip", m.nft.name); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { return m.Health() == nil }, 6*time.Second)
		if err := os.WriteFile("/tmp/nat-ready", []byte("ready"), 0600); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { _, err := os.Stat("/tmp/nat-stop"); return err == nil }, 30*time.Second)
		apply(t, m)
		got, err := m.nft.run(t.Context(), "", "list", "tables")
		if err != nil || strings.Contains(string(got), m.nft.name) {
			t.Fatal("NAT teardown", err, string(got))
		}
	case "allow":
		ping(t, me+":24681", 1024)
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
