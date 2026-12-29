package control

import (
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Exercise the real preview, capability gate and per-node secret injection.
// Every socket is restricted to loopback and reserved until its Node starts.
func TestMultihopAssignmentEndToEnd(t *testing.T) {
	t.Setenv("HOPAXIS_WG_FILE", "")
	s, _ := fixture(t)
	listen := func() net.Listener {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		return ln
	}
	target := listen()
	go func() {
		for {
			conn, err := target.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}()
		}
	}()
	c := spec.Catalog{}
	reserved := map[string]net.Listener{}
	for _, id := range []string{"a", "ix", "ix2", "x", "y"} {
		reserved[id] = listen()
		port := reserved[id].Addr().(*net.TCPAddr).Port
		c.Nodes = append(c.Nodes, spec.Node{ID: id, Address: "127.0.0.1", Bind: "127.0.0.1", Pool: strconv.Itoa(port)})
	}
	base := submit(t, s, c, 1)
	peers := map[string]*x509.Certificate{}
	for _, id := range []string{"a", "ix", "ix2", "x"} {
		peers[id] = join(t, s, id)
	}
	c.Templates = []spec.Template{{
		ID: "t", Driver: "gost", Protocol: "tcp", Allow: []string{"127.0.0.1"},
		Paths:  []spec.Path{{Entry: "a", Hops: []string{"ix", "ix2"}}},
		Policy: &spec.ExitPolicy{Strategy: "round_robin", Exits: []string{"x", "y"}},
	}}
	c.Services = []spec.Service{{ID: "svc", TemplateID: "t", Target: target.Addr().String()}}
	p, err := s.preview("admin", base.Revision, c, nil)
	if err != nil {
		t.Fatal(err)
	}
	entry := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{"gost-relay", "exit-policy-v1"}}}
	if _, err = s.exchange(peers["a"], entry); err != nil {
		t.Fatal(err)
	}
	if _, err = s.apply("admin", p.ID); err == nil || !strings.Contains(err.Error(), "离线") {
		t.Fatalf("unregistered standby not rejected: %v", err)
	}
	peers["y"] = join(t, s, "y")
	if _, err = s.apply("admin", p.ID); err == nil || !strings.Contains(err.Error(), "多级隧道") {
		t.Fatalf("legacy entry not rejected: %v", err)
	}
	entry.Status.Drivers = append(entry.Status.Drivers, "gost-chain-v1")
	if _, err = s.exchange(peers["a"], entry); err != nil {
		t.Fatal(err)
	}
	j, err := s.apply("admin", p.ID)
	if err != nil || !slices.Equal(j.Nodes, []string{"x", "y", "ix2", "ix", "a"}) {
		t.Fatalf("unexpected deployment order %v, %v", j.Nodes, err)
	}
	credentials := make(map[string]string)
	var ingress *driver.Manager
	for _, id := range j.Nodes {
		node, err := driver.New(driver.Options{DataDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { node.Close() })
		report := spec.Report{Status: spec.NodeStatus{ID: id, Drivers: node.Capabilities()}}
		reply, err := s.exchange(peers[id], report)
		if err != nil || reply.Target == nil || len(reply.Target.Listeners) != 1 {
			t.Fatalf("assignment for %s: %v", id, err)
		}
		l := reply.Target.Listeners[0]
		if id != "a" {
			if l.Tunnel.Key == "" || l.Tunnel.Password == "" || len(l.RelayChain) != 0 || len(l.Alternatives) != 0 {
				t.Fatal("missing or unrelated relay material")
			}
			credentials[l.ID] = l.Tunnel.Password
		} else {
			ingress = node
			if len(l.RelayChain) != 2 || len(l.Alternatives) != 1 {
				t.Fatal("partial relay assignment")
			}
			for _, hop := range []spec.Tunnel{l.RelayChain[0], l.RelayChain[1], *l.Tunnel, l.Alternatives[0]} {
				if hop.Password == "" || hop.Password != credentials[hop.RelayID] || hop.CA == "" || hop.Key != "" || hop.Cert != "" {
					t.Fatal("wrong client credentials or server key disclosure")
				}
			}
		}
		reserved[id].Close()
		if err = node.Apply(t.Context(), reply.Target.Listeners); err != nil {
			t.Fatalf("apply %s: %v", id, err)
		}
		report.Applied, report.Operation = reply.Target.Generation, reply.Target.Operation
		if _, err = s.exchange(peers[id], report); err != nil {
			t.Fatal(err)
		}
	}
	st, err := s.state("", true)
	if err != nil || st.Revision != j.Revision {
		t.Fatalf("assignment not committed: %v", err)
	}
	public, err := json.Marshal([]any{p, st})
	if err != nil {
		t.Fatal(err)
	}
	for _, password := range credentials {
		if strings.Contains(string(public), password) {
			t.Fatal("relay secrets leaked into preview or state")
		}
	}
	for i := range 2 {
		conn, err := net.DialTimeout("tcp4", st.Plan.Routes[0].Endpoint, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := conn.Write([]byte("ok")); err != nil {
			conn.Close()
			t.Fatal(err)
		}
		var got [2]byte
		_, err = io.ReadFull(conn, got[:])
		conn.Close()
		if err != nil || string(got[:]) != "ok" || ingress.ExitStatus()[0].Branch != i {
			t.Fatalf("route through branch %d failed: %v", i, err)
		}
	}
}
