package control

import (
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Each manager is an independent Node. Reserve both transports exclusively
// on loopback until the real assignment opens the corresponding listener.
func TestRelayPathsControllerToNodes(t *testing.T) {
	t.Setenv("HOPAXIS_WG_FILE", "")
	s, _ := fixture(t)
	type pair struct {
		tcp net.Listener
		udp net.PacketConn
	}
	reserve := func() pair {
		t.Helper()
		for range 12 {
			tcp, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			udp, err := net.ListenPacket("udp4", tcp.Addr().String())
			if err != nil {
				tcp.Close()
				continue
			}
			t.Cleanup(func() { tcp.Close(); udp.Close() })
			return pair{tcp, udp}
		}
		t.Fatal("no loopback port available")
		return pair{}
	}
	target := reserve()
	go func() {
		for {
			conn, err := target.tcp.Accept()
			if err != nil {
				return
			}
			go func() { defer conn.Close(); _, _ = io.Copy(conn, conn) }()
		}
	}()
	go func() {
		var packet [2048]byte
		for {
			n, peer, err := target.udp.ReadFrom(packet[:])
			if err != nil {
				return
			}
			_, _ = target.udp.WriteTo(packet[:n], peer)
		}
	}()
	c := spec.Catalog{}
	ports := map[string]pair{}
	for _, id := range []string{"a", "ix", "ix-b", "tail", "tail-b", "x", "y"} {
		p := reserve()
		ports[id] = p
		c.Nodes = append(c.Nodes, spec.Node{ID: id, Address: "127.0.0.1", Bind: "127.0.0.1", Pool: strconv.Itoa(p.tcp.Addr().(*net.TCPAddr).Port)})
	}
	base := submit(t, s, c, 1)
	peers := map[string]*x509.Certificate{}
	for _, node := range c.Nodes {
		peers[node.ID] = join(t, s, node.ID)
	}
	legacy := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{"gost-relay", "exit-policy-v1", "gost-chain-v1", "targets-v1"}}}
	if _, err := s.exchange(peers["a"], legacy); err != nil {
		t.Fatal(err)
	}
	c.Templates = []spec.Template{{ID: "t", Driver: "gost", Protocol: "both", TransitMeter: true, Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "a", Hops: []string{"ix", "tail", "x"}}}}}
	c.Services = []spec.Service{{ID: "s", TemplateID: "t", Target: target.tcp.Addr().String()}}
	denyLegacy := func() spec.Preview {
		t.Helper()
		p, err := s.preview("admin", base.Revision, c, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.apply("admin", p.ID); err == nil || !strings.Contains(err.Error(), "需升级") {
			t.Fatalf("old entry accepted %v, err %v", p.Plan.Routes, err)
		}
		return p
	}
	denyLegacy() // fixed chain alone requires the new entry capability
	path := &c.Templates[0].Paths[0]
	path.HopCandidates = [][]string{{"ix-b"}, {"tail-b"}}
	denyLegacy()
	c.Templates[0].Policy = &spec.ExitPolicy{Strategy: "failover", Exits: []string{"x", "y"}}
	path.Hops, path.HopCandidates = nil, nil
	c.Services[0].Targets = &spec.TargetPool{Strategy: "failover", Addresses: []string{c.Services[0].Target, reserve().tcp.Addr().String()}}
	denyLegacy() // multi-exit target pool, without an intermediate
	c.Services[0].Targets = nil
	path.Hops = []string{"ix", "tail"}
	path.HopCandidates = [][]string{{"ix-b"}, {"tail-b"}}
	preview := denyLegacy()
	managers := map[string]*driver.Manager{}
	for _, node := range c.Nodes {
		m, err := driver.New(driver.Options{DataDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { m.Close() })
		managers[node.ID] = m
	}
	legacy.Status.Drivers = managers["a"].Capabilities()
	if _, err := s.exchange(peers["a"], legacy); err != nil {
		t.Fatal(err)
	}
	job, err := s.apply("admin", preview.ID)
	if err != nil {
		t.Fatal(err)
	}
	secrets := map[string]string{}
	for _, id := range job.Nodes {
		m := managers[id]
		report := spec.Report{Status: spec.NodeStatus{ID: id, Drivers: m.Capabilities()}}
		reply, err := s.exchange(peers[id], report)
		if err != nil || reply.Target == nil || len(reply.Target.Listeners) != 1 {
			t.Fatalf("%s assignment: %v", id, err)
		}
		l := reply.Target.Listeners[0]
		if id == "a" {
			if len(l.RelayPaths) != 3 {
				t.Fatalf("partial standby assignment: %d", len(l.RelayPaths))
			}
			for _, p := range l.RelayPaths {
				if len(p.RelayChain) != 2 || len(p.Exits) != 2 {
					t.Fatal("incomplete standby path")
				}
				for _, segment := range append([]spec.Tunnel{p.RelayChain[0], p.RelayChain[1]}, p.Exits...) {
					if segment.Password == "" || segment.Password != secrets[segment.RelayID] || segment.CA == "" || segment.Key != "" || segment.Cert != "" {
						t.Fatal("incorrect standby client secret")
					}
				}
			}
		} else {
			if l.Tunnel.Key == "" || len(l.RelayPaths) != 0 {
				t.Fatal("unrelated material on relay")
			}
			secrets[l.ID] = l.Tunnel.Password
		}
		ports[id].tcp.Close()
		ports[id].udp.Close()
		if err := m.Apply(t.Context(), reply.Target.Listeners); err != nil {
			t.Fatalf("%s apply: %v", id, err)
		}
		report.Applied, report.Operation = reply.Target.Generation, reply.Target.Operation
		if _, err = s.exchange(peers[id], report); err != nil {
			t.Fatal(err)
		}
	}
	state, err := s.state("", true)
	if err != nil || state.Revision != job.Revision {
		t.Fatalf("commit: %v", err)
	}
	raw, err := json.Marshal([]any{state, preview})
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range secrets {
		if strings.Contains(string(raw), secret) {
			t.Fatal("standby secret leaked into state")
		}
	}
	probe := func(branch, path int) {
		t.Helper()
		for _, network := range []string{"tcp4", "udp4"} {
			conn, err := net.DialTimeout(network, state.Plan.Routes[0].Endpoint, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(5 * time.Second))
			if _, err = conn.Write([]byte("ok")); err != nil {
				t.Fatal(err)
			}
			var got [2]byte
			if _, err = io.ReadFull(conn, got[:]); err != nil || string(got[:]) != "ok" {
				t.Fatalf("failed %s forwarding for path %d: %v", network, path, err)
			}
			st := managers["a"].ExitStatus()
			if len(st) != 1 || st[0].Branch != branch || st[0].RelayPath != path {
				t.Fatalf("expected branch %d path %d, got %+v", branch, path, st)
			}
		}
	}
	probe(0, 0)
	for i, failed := range []string{"tail", "ix", "x"} {
		if err := managers[failed].Apply(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
		probe([]int{0, 0, 1}[i], []int{1, 3, 3}[i])
	}
}
