//go:build linux && hopaxis_isolated

package control

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/node"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type pathLab struct {
	s      *Server
	t      *testing.T
	server *httptest.Server
	nodes  map[string]node.Options
	stop   map[string]func()
	target string
	sent   atomic.Int64
	rev    int64
	c      spec.Catalog
}

func newPathLab(t *testing.T, ids ...string) *pathLab {
	s, _ := fixture(t)
	server := httptest.NewUnstartedServer(s.Handler())
	server.TLS = testTLSConfig(t, s)
	server.StartTLS()
	t.Cleanup(server.Close)
	tcp, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { tcp.Close() })
	udp, e := net.ListenPacket("udp4", tcp.Addr().String())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { udp.Close() })
	l := &pathLab{s: s, t: t, server: server, nodes: map[string]node.Options{}, stop: map[string]func(){}, target: tcp.Addr().String()}
	go func() {
		for {
			conn, e := tcp.Accept()
			if e != nil {
				return
			}
			go func() {
				defer conn.Close()
				b := make([]byte, 64<<10)
				for {
					n, e := conn.Read(b)
					if n > 0 {
						l.sent.Add(int64(n))
						if _, err := conn.Write(b[:n]); err != nil {
							return
						}
					}
					if e != nil {
						return
					}
				}
			}()
		}
	}()
	go func() {
		b := make([]byte, 65536)
		for {
			n, peer, e := udp.ReadFrom(b)
			if e != nil {
				return
			}
			l.sent.Add(int64(n))
			_, _ = udp.WriteTo(b[:n], peer)
		}
	}()
	for i, id := range ids {
		bind := "127.0.0." + strconv.Itoa(i+2)
		l.c.Nodes = append(l.c.Nodes, spec.Node{ID: id, Name: "qa-" + id, Address: bind, EgressIP: "127.0.0.1", Bind: bind, Pool: fmt.Sprintf("%d-%d", 22000+i*32, 22031+i*32)})
	}
	l.rev = submit(t, s, l.c, 1).Revision
	t.Cleanup(func() {
		for _, stop := range l.stop {
			stop()
		}
	})
	for _, id := range ids {
		v, e := s.registration(id, false)
		if e != nil {
			t.Fatal(e)
		}
		token := filepath.Join(t.TempDir(), "join")
		if e = os.WriteFile(token, []byte(v["token"].(string)), 0600); e != nil {
			t.Fatal(e)
		}
		l.nodes[id] = node.Options{ID: id, Controller: server.URL, Fingerprint: s.Fingerprint(), Version: "dev", TokenFile: token, Driver: driver.Options{DataDir: t.TempDir()}}
		l.start(id)
	}
	return l
}
func (l *pathLab) start(id string) {
	if _, running := l.stop[id]; running {
		l.t.Fatal("already running")
	}
	ctx, cancel := context.WithCancel(l.t.Context())
	done := make(chan error, 1)
	opt := l.nodes[id]
	go func() { done <- node.Run(ctx, opt) }()
	l.stop[id] = func() {
		cancel()
		if e := <-done; e != nil {
			l.t.Error(id, e)
		}
		delete(l.stop, id)
	}
}
func (l *pathLab) wait(label string, check func(spec.State) bool) spec.State {
	l.t.Helper()
	var st spec.State
	for deadline := time.Now().Add(43 * time.Second); time.Now().Before(deadline); {
		var e error
		st, e = l.s.state("", true)
		if e != nil {
			l.t.Fatal(e)
		}
		if check(st) {
			return st
		}
		for _, j := range st.Jobs {
			if j.Revision == l.rev && (j.Status == "rolling_back" || j.Status == "failed") {
				l.t.Fatal(j.Error)
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	for _, n := range st.Nodes {
		l.t.Logf("node=%s drivers=%v err=%s", n.ID, n.Drivers, n.Error)
	}
	l.t.Fatal("timeout waiting for " + label)
	return st
}
func (l *pathLab) ready(need string) {
	l.wait("node capability "+need, func(s spec.State) bool {
		for _, n := range s.Nodes {
			if !n.Online || !slices.Contains(n.Drivers, need) {
				return false
			}
		}
		return len(s.Nodes) == len(l.nodes)
	})
}
func (l *pathLab) apply() spec.State {
	l.t.Helper()
	j := submit(l.t, l.s, l.c, l.rev)
	l.rev = j.Revision
	return l.wait("deployment", func(st spec.State) bool { return st.Revision == l.rev })
}
func (l *pathLab) transfer(address string, success bool) {
	l.t.Helper()
	for _, netw := range []string{"tcp", "udp"} {
		before := l.sent.Load()
		c, e := net.DialTimeout(netw+"4", address, 2*time.Second)
		if e != nil {
			l.t.Fatal(e)
		}
		until := 5 * time.Second
		if !success {
			until = 2600 * time.Millisecond
		}
		c.SetDeadline(time.Now().Add(until))
		payload := make([]byte, 1024)
		rand.Read(payload)
		buf := make([]byte, len(payload))
		_, e = c.Write(payload)
		if e == nil {
			_, e = io.ReadFull(c, buf)
		}
		c.Close()
		if success != (e == nil && bytes.Equal(payload, buf)) || !success && l.sent.Load() != before {
			l.t.Fatal(netw, address, "expected echo", success, e, l.sent.Load()-before)
		}
	}
}

func TestFXPBranchDelivery(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_FXP") != "yes" {
		t.Skip("requires an authorized FXP binary in the isolated lab")
	}
	l := newPathLab(t, "a", "b", "ix", "second", "x", "y")
	l.ready(spec.FXPRouteFeature)
	for i := 0; i < 2; i++ {
		l.c.Nodes[i].Pool = "21101-21104"
	}
	l.c.EntryGroups = []spec.EntryGroup{{ID: "fronts", Name: "Fronts", Nodes: []string{"a", "b"}}}
	l.c.ExitGroups = []spec.ExitGroup{{ID: "ends", Name: "Ends", Nodes: []string{"x", "y"}}}
	l.c.Templates = []spec.Template{{ID: "test", Protocol: "both", Driver: "fxp-v2udp", Allow: []string{"127.0.0.1"}, EntryGroup: "fronts", GroupPath: &spec.Path{Hops: []string{"ix", "second"}}, ExitGroup: "ends", Policy: &spec.ExitPolicy{Strategy: "failover"}, Meter: true, TransitMeter: true}}
	l.c.Services = []spec.Service{{ID: "r", TemplateID: "test", Port: 21101, Target: l.target, UpMbps: 12, DownMbps: 12}}
	st := l.apply()
	if len(st.Plan.Listeners) != 14 || len(st.Plan.Routes) != 2 {
		t.Fatalf("unexpected expansion %d %d", len(st.Plan.Listeners), len(st.Plan.Routes))
	}
	raw, _ := json.Marshal(st.Plan)
	if bytes.Contains(raw, []byte(`"key"`)) {
		t.Fatal("credentials in public plan")
	}
	for _, r := range st.Plan.Routes {
		if len(r.Exits) != 2 || len(r.Exits[1].Via) != 3 || len(r.Exits[1].ListenerIDs) != 4 || r.Exits[0].Via[0] == r.Exits[1].Via[0] {
			t.Fatal("branches not isolated")
		}
		t.Logf("%s via %v, %v", r.Endpoint, r.Exits[0].Via, r.Exits[1].Via)
		l.transfer(r.Endpoint, true)
	}
	l.stop["x"]()
	time.Sleep(350 * time.Millisecond)
	for _, r := range st.Plan.Routes {
		l.transfer(r.Endpoint, true)
	}
	t.Log("primary stopped, alternate delivered over two fixed relays")
	l.stop["y"]()
	time.Sleep(350 * time.Millisecond)
	l.transfer(st.Plan.Routes[0].Endpoint, false)
	t.Log("both exits stopped, no payload reached target")
	l.start("x")
	time.Sleep(1500 * time.Millisecond)
	l.transfer(st.Plan.Routes[0].Endpoint, true)
	l.stop["second"]()
	time.Sleep(350 * time.Millisecond)
	l.transfer(st.Plan.Routes[0].Endpoint, false)
	t.Log("required second relay stopped, no direct fallback")
	l.start("second")
	time.Sleep(1500 * time.Millisecond)
	l.transfer(st.Plan.Routes[0].Endpoint, true)
	t.Logf("receipts=%d, exact echo bytes=%d", len(st.Nodes), l.sent.Load())
	if l.sent.Load() != 12288 {
		t.Fatal("duplicated data")
	}
}

func TestStreamDelivery(t *testing.T) {
	if os.Getenv("HOPAXIS_ALLOW_STREAM") != "1" {
		t.Skip("needs isolated Nginx")
	}
	l := newPathLab(t, "a", "x", "y")
	l.ready(spec.StreamFeature)
	const domain = "relay.test"
	admin := webClient{base: l.server.URL + "/api/v2", http: l.server.Client()}.login(t)
	var vi uint64
	save := func(cmd streamWrite, code int) streamInfo {
		t.Helper()
		cmd.Version, cmd.Confirm = vi, true
		body, _ := json.Marshal(cmd)
		raw, _ := admin.call(t, "POST /streams", string(body), code)
		if bytes.Contains(raw, []byte("PRIVATE KEY")) || bytes.Contains(raw, []byte("BEGIN CERTIFICATE")) {
			t.Fatal("data leaked")
		}
		var r streamInfo
		if code == 200 {
			if e := json.Unmarshal(raw, &r); e != nil {
				t.Fatal(e)
			}
			vi++
		}
		return r
	}
	edit := streamWrite{Action: "save", Name: "test", Protocol: "both", Entries: []string{"a"}, Exits: []string{"x", "y"}}
	plain := save(edit, 200)
	l.c.Templates = []spec.Template{{ID: "stream", Name: "Stream", Driver: "nginx", StreamProfile: plain.ID, Protocol: "both", Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "a"}}, Policy: &spec.ExitPolicy{Strategy: "failover", Exits: []string{"x", "y"}}, Meter: true}}
	l.c.Services = []spec.Service{{ID: "one", TemplateID: "stream", Target: l.target}}
	st := l.apply()
	first := st.Plan.Routes[0]
	l.transfer(first.Endpoint, true)
	t.Log("plain: TCP and UDP delivered")
	edit.ID = plain.ID
	for i := range 2 {
		ca, e := identity.Authority("qa")
		if e != nil {
			t.Fatal(e)
		}
		server, e := ca.Server(domain, domain)
		if e != nil {
			t.Fatal(e)
		}
		edit.SNI = domain
		edit.Certificate = server.Cert + ca.Cert
		edit.Key = ca.Key
		save(edit, 422)
		edit.Key = server.Key
		r := save(edit, 200)
		if r.SHA == "" || r.Expires == 0 {
			t.Fatal("certificate status missing")
		}
		l.c.Templates[0].StreamProfile = r.ID
		st = l.apply()
		route := st.Plan.Routes[0]
		if first.Endpoint != route.Endpoint || first.Exits[0].Endpoint != route.Exits[0].Endpoint {
			t.Fatal("certificate moved entry or exit")
		}
		l.transfer(route.Endpoint, true)
		roots := x509.NewCertPool()
		roots.AppendCertsFromPEM([]byte(ca.Cert))
		outer, err := tls.Dial("tcp4", route.Exits[0].Endpoint, &tls.Config{ServerName: domain, RootCAs: roots, MinVersion: tls.VersionTLS12})
		if err != nil {
			t.Fatal(err)
		}
		outer.Close()
		save(streamWrite{Action: "remove", ID: r.ID}, 409)
		raw, _ := admin.call(t, "GET /streams", "", 200)
		if bytes.Contains(raw, []byte("PRIVATE KEY")) || bytes.Contains(raw, []byte("BEGIN CERTIFICATE")) {
			t.Fatal("cert material in listing")
		}
		var data []byte
		if err := l.s.db.QueryRow("SELECT body FROM assignments WHERE id=?", "x").Scan(&data); err != nil || bytes.Contains(data, []byte("PRIVATE KEY")) || bytes.Contains(data, []byte("BEGIN CERTIFICATE")) {
			t.Fatal("persisted assignment secret", err)
		}
		for _, nodeID := range []string{"a", "x"} {
			fp, err := streamPeerID(l.s.db, nodeID)
			if err != nil {
				t.Fatal(err)
			}
			a := spec.Assignment{Listeners: listeners(st.Plan, nodeID)}
			if e := l.s.db.Update(func(tx *sql.Tx) error { return l.s.issueStreamMaterial(tx, &a, fp) }); e != nil {
				t.Fatal(e)
			}
			if (a.Listeners[0].Stream.Material.PrivateKey != "") != (nodeID == "x") {
				t.Fatal("secret delivery scope")
			}
		}
		if i == 1 {
			l.stop["x"]()
			time.Sleep(500 * time.Millisecond)
			l.transfer(route.Endpoint, true)
			t.Log("TLS peer stopped, both protocols used authorized backup")
			l.start("x")
			time.Sleep(1800 * time.Millisecond)
			l.stop["y"]()
			time.Sleep(400 * time.Millisecond)
			l.transfer(route.Endpoint, true)
			l.start("y")
			time.Sleep(time.Second)
		}
		save(streamWrite{Action: "remove", ID: edit.ID}, 200)
		edit.ID = r.ID
		t.Logf("TLS %d: pinned identity, real TCP + UDP and stable entry, key scope confirmed", i+1)
	}
	edit.SNI, edit.Certificate, edit.Key = "", "", ""
	updated := save(edit, 200)
	l.c.Templates[0].StreamProfile = updated.ID
	st = l.apply()
	l.transfer(st.Plan.Routes[0].Endpoint, true)
	save(streamWrite{Action: "remove", ID: edit.ID}, 200)
	// An OS conflict invisible to the planner must compensate without
	// changing the working listener or disturbing the external process.
	collision, err := net.Listen("tcp4", "127.0.0.2:22001")
	if err != nil {
		t.Fatal(err)
	}
	defer collision.Close()
	broken := l.c
	broken.Services = append(slices.Clone(l.c.Services), spec.Service{ID: "other", Port: 22001, Target: l.target, TemplateID: "stream"})
	job := submit(t, l.s, broken, l.rev)
	l.wait("rollback after port conflict", func(st spec.State) bool {
		return st.Revision == l.rev && slices.ContainsFunc(st.Jobs, func(j spec.Job) bool { return j.ID == job.ID && j.Status == "failed" })
	})
	l.transfer(st.Plan.Routes[0].Endpoint, true)
	t.Log("OS port conflict compensated; original TCP and UDP listeners healthy")
	l.c.Templates = nil
	l.c.Services = nil
	l.apply()
	save(streamWrite{Action: "remove", ID: updated.ID}, 200)
	raw, _ := admin.call(t, "GET /streams", "", 200)
	if strings.Contains(string(raw), "stream-") {
		t.Fatal("remaining resources")
	}
	t.Log("removed TLS, confirmed plain echo, removed related listeners and all profile versions")
}

func TestForwardxWGDelivery(t *testing.T) {
	if os.Getenv("HOPAXIS_ALLOW_FORWARDXWG") != "1" {
		t.Skip("requires separate validated compatibility package")
	}
	l := newPathLab(t, "a", "x")
	l.ready(spec.ForwardxWGFeature)
	ip := netip.MustParseAddr
	config := wgDefinition{Name: "mesh", Transport: "forwardxwg", MTU: 1320, Members: []wgMember{
		{Node: "a", Local: ip("10.211.44.1"), Listen: 24100, External: 24100, Outer: ip("127.0.0.2")},
		{Node: "x", Local: ip("10.211.44.2")},
	}, Edges: []wgEdge{{From: "x", To: "a", Ports: []uint16{22002}}}}
	var rev uint64
	change := func(action string) {
		t.Helper()
		if e := l.s.db.Update(func(tx *sql.Tx) error {
			v, e := wgChange(tx, wgEdit{Revision: rev, Catalog: l.rev, Definition: config, Action: action, Confirm: true})
			rev = v.Revision
			return e
		}); e != nil {
			t.Fatal(e)
		}
		l.wait(action, func(st spec.State) bool {
			v, e := loadManagedWG(l.s.db)
			if e != nil {
				t.Fatal(e)
			}
			x := v.Networks["mesh"]
			if action == "remove" {
				return x == nil
			}
			for id, a := range x.Peers {
				if a.State == "failed" {
					t.Fatal("member", id, a.Reason)
				}
			}
			return x.ready() && slices.Contains(st.Nodes[0].Drivers, "wireguard-v1") && slices.Contains(st.Nodes[1].Drivers, "wireguard-v1")
		})
	}
	change("save")
	l.c.Templates = []spec.Template{{ID: "back", Driver: "gost", Protocol: "both", Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "a"}}, Meter: true, WireGuard: "mesh", Policy: &spec.ExitPolicy{Strategy: "reverse", Exits: []string{"x"}, ReversePort: 22002}}}
	for round := range 2 {
		l.c.Services = []spec.Service{{ID: "test", TemplateID: "back", Target: l.target, Port: 22001}}
		st := l.apply()
		route := st.Plan.Routes[0]
		if len(route.Via) != 1 || route.Via[0] != "10.211.44.1:22002" {
			t.Fatal("not the private reverse link", route)
		}
		l.wait("reverse ready", func(st spec.State) bool {
			for _, n := range st.Nodes {
				if n.ID == "a" && slices.ContainsFunc(n.Exits, func(v spec.ExitStatus) bool { return v.Connected }) {
					return true
				}
			}
			return false
		})
		l.transfer(route.Endpoint, true)
		t.Logf("authorized companion %d: TCP & UDP over authenticated reverse link via private listener", round+1)
		if round == 0 {
			l.stop["x"]()
			time.Sleep(300 * time.Millisecond)
			l.transfer(route.Endpoint, false)
			l.start("x")
			time.Sleep(3 * time.Second)
			l.transfer(route.Endpoint, true)
			t.Log("outbound peer offline failed closed; recovered on local key restart")
		}
		l.c.Services = nil
		l.apply()
		if round == 0 {
			change("rotate")
		}
	}
	l.c.Templates = nil
	l.apply()
	change("remove")
	check, e := net.ListenPacket("udp4", "0.0.0.0:24100")
	if e != nil {
		t.Fatal("UDP socket remained after revocation", e)
	}
	check.Close()
}
