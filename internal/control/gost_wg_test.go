package control

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/wgtunnel"
)

func gostWGSetup(t *testing.T) (*Server, spec.Catalog, map[string]*x509.Certificate) {
	t.Helper()
	s, c := fixture(t)
	c.Nodes[0].Address, c.Nodes[0].Bind, c.Nodes[0].EgressIP = "127.0.0.1", "127.0.0.1", "10.1.0.1"
	c.Nodes[1].Pool = "20001"
	c.Templates = []spec.Template{{ID: "t", Driver: "gost", Protocol: "tcp", Carrier: "tcp", WireGuard: "peer", Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}, Allow: []string{"127.0.0.1"}}}
	c.Services = []spec.Service{{ID: "one", TemplateID: "t", Target: "127.0.0.1:30111", Port: 19999}}
	return s, c, map[string]*x509.Certificate{"a": join(t, s, "a"), "ix": join(t, s, "ix")}
}

func TestGOSTWGRequiresBothPeers(t *testing.T) {
	s, c, peers := gostWGSetup(t)
	src, dst := netip.MustParseAddr("10.1.0.1"), netip.MustParseAddrPort("10.1.0.2:20001")
	pair := spec.GOSTWGPeers([]byte("public-a"), []byte("public-b"))
	drivers := []string{"gost-relay", "wireguard-v1", "gost-carrier-v1", spec.GOSTWireGuardFeature}
	report := func(id string, capable bool, key string) spec.Reply {
		t.Helper()
		st := spec.NodeStatus{ID: id, Drivers: drivers}
		if !capable {
			st.Drivers = drivers[:3]
		}
		if key != "" {
			st.GOSTWGGrants = map[string]string{spec.GOSTWGGrant("peer", src, dst, id == "ix"): key}
		}
		reply, err := s.exchange(peers[id], spec.Report{Status: st})
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(reply.Features, spec.GOSTWireGuardFeature) != capable {
			t.Fatal("incorrect feature negotiation")
		}
		return reply
	}
	p, err := s.preview("admin", 1, c, nil)
	if err != nil {
		t.Fatal(err)
	}
	blocked := func(want string) {
		t.Helper()
		if _, e := s.apply("admin", p.ID); e == nil || !strings.Contains(e.Error(), want) {
			t.Fatalf("expected %s, got %v", want, e)
		}
	}
	report("a", false, "")
	report("ix", true, pair)
	blocked("a 未上报")
	report("a", true, pair)
	report("ix", false, "")
	blocked("ix 未上报")
	report("ix", true, "")
	blocked("授权不匹配")
	report("ix", true, spec.GOSTWGPeers([]byte("public-b"), []byte("public-a")))
	blocked("授权不匹配")
	report("ix", true, pair)
	bad := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: drivers, GOSTWGGrants: map[string]string{"bad": "private-material"}}}
	if _, err = s.exchange(peers["a"], bad); err == nil || strings.Contains(err.Error(), "private-material") {
		t.Fatal("invalid heartbeat accepted or echoed")
	}
	for _, admin := range []bool{false, true} {
		st, e := s.state("", admin)
		if e != nil {
			t.Fatal(e)
		}
		buf, e := json.Marshal([]any{st, p})
		if e != nil || strings.Contains(string(buf), pair) || strings.Contains(string(buf), "gost_wg_grants") {
			t.Fatal("grant material leaked in API response")
		}
	}
	job, err := s.apply("admin", p.ID)
	if err != nil || !slices.Equal(job.Nodes, []string{"ix", "a"}) {
		t.Fatal("unexpected deployment", job.Nodes, err)
	}
	// A peer withdrew its permission after confirmation, before the first
	// assignment. Only an empty compensation may be sent to the exit.
	report("a", false, "")
	reply := report("ix", true, pair)
	if reply.Target == nil || len(reply.Target.Listeners) != 0 || reply.Target.Generation != job.Revision*2+1 {
		t.Fatal("revoked peer received a private assignment")
	}
	d, err := active(s.db)
	if err != nil || d.Job.Status != "rolling_back" || !strings.Contains(d.Job.Error, "a 未上报") {
		t.Fatal("missing compensation", d.Job.Status, d.Job.Error, err)
	}
}

// Run both new carriers and all four TLS-based modes over the very same
// loopback-only WireGuard peer pair, including real driver ACKs and traffic.
func TestGOSTWGDeploymentEndToEnd(t *testing.T) {
	s, c, peers := gostWGSetup(t)
	listen := func() net.Listener {
		t.Helper()
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		return l
	}
	target, reserve := listen(), listen()
	c.Services[0].Target = target.Addr().String()
	c.Services[0].Port = reserve.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			conn, err := target.Accept()
			if err != nil {
				return
			}
			go func() { defer conn.Close(); _, _ = io.Copy(conn, conn) }()
		}
	}()
	key := func() (string, string) {
		sk, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return base64.StdEncoding.EncodeToString(sk.Bytes()), base64.StdEncoding.EncodeToString(sk.PublicKey().Bytes())
	}
	a, pa := key()
	b, pb := key()
	outer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	ep := outer.LocalAddr().(*net.UDPAddr).AddrPort()
	outer.Close()
	src, dst := netip.MustParseAddr("10.1.0.1"), netip.MustParseAddrPort("10.1.0.2:20001")
	nodes := map[string]*driver.Manager{}
	report := map[string]*spec.Report{}
	exchange := func(id string) spec.Reply {
		t.Helper()
		reply, err := s.exchange(peers[id], *report[id])
		if err != nil {
			t.Fatal(err)
		}
		return reply
	}
	for id, conf := range map[string]wgtunnel.Profile{
		"a":  {Name: "peer", Local: src, Peer: dst.Addr(), PrivateKey: a, PeerKey: pb, Endpoint: ep, Dial: []netip.AddrPort{dst}, GOSTTCP: []uint16{dst.Port()}},
		"ix": {Name: "peer", Local: dst.Addr(), Peer: src, PrivateKey: b, PeerKey: pa, ListenPort: ep.Port(), Accept: []uint16{dst.Port()}, GOSTTCP: []uint16{dst.Port()}},
	} {
		data, err := json.Marshal([]wgtunnel.Profile{conf})
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "wg.json")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOPAXIS_WG_FILE", path)
		m, err := driver.New(driver.Options{DataDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { m.Close() })
		nodes[id] = m
		report[id] = &spec.Report{Status: spec.NodeStatus{ID: id, Drivers: m.Capabilities()}}
		if !slices.Contains(exchange(id).Features, spec.GOSTWireGuardFeature) {
			t.Fatal("missing grant negotiation")
		}
		report[id].Status.GOSTWGGrants = m.GOSTWGGrants()
		exchange(id)
	}
	rev := int64(1)
	for _, mode := range []string{"tcp", "mux-tcp", "wss", "mux-wss", "mux-tls", "tls"} {
		c.Templates[0].Carrier = mode
		job := submit(t, s, c, rev)
		if !slices.Equal(job.Nodes, []string{"ix", "a"}) {
			t.Fatal("unexpected deployment order", job.Nodes)
		}
		for _, id := range job.Nodes {
			reply := exchange(id)
			if reply.Target == nil || len(reply.Target.Listeners) != 1 {
				t.Fatalf("missing %s assignment %s", mode, id)
			}
			l := reply.Target.Listeners[0]
			if l.Tunnel.HasCredentials() == spec.GOSTWireGuardCarrier(mode) || l.WireGuard != "peer" || l.Tunnel.Carrier != mode && !(mode == "tls" && l.Tunnel.Carrier == "") {
				t.Fatal("wrong credentials or carrier", mode, id)
			}
			reserve.Close()
			if err := nodes[id].Apply(t.Context(), reply.Target.Listeners); err != nil {
				t.Fatal(mode, id, err)
			}
			report[id].Applied, report[id].Operation = reply.Target.Generation, reply.Target.Operation
			exchange(id)
		}
		state, err := s.state("", true)
		if err != nil || state.Revision != job.Revision {
			t.Fatal("assignment not committed", mode, err)
		}
		rev = state.Revision
		conn, err := net.DialTimeout("tcp4", state.Plan.Routes[0].Endpoint, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		conn.SetDeadline(time.Now().Add(15 * time.Second))
		if _, err = conn.Write([]byte(mode)); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(mode))
		if _, err = io.ReadFull(conn, got); err != nil || string(got) != mode {
			t.Fatal("broken relay", mode, err)
		}
		conn.Close()
		if spec.GOSTWireGuardCarrier(mode) {
			// Reinstalling an entry needs a fresh report. The initial heartbeat
			// negotiates the private status field without receiving a stale link.
			saved := *report["a"]
			report["a"].Applied, report["a"].Operation, report["a"].Status.GOSTWGGrants = 0, "", nil
			if exchange("a").Target != nil {
				t.Fatal("replayed assignment before peer validation")
			}
			report["a"].Status.GOSTWGGrants = nodes["a"].GOSTWGGrants()
			if exchange("a").Target == nil {
				t.Fatal("missing verified replay")
			}
			*report["a"] = saved
			exchange("a")
		}
	}
}
