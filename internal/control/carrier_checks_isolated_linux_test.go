//go:build linux && hopaxis_isolated

package control

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type carrierLab struct {
	*pathLab
	web webClient
}

func carrierFixture(t *testing.T, ids ...string) *carrierLab {
	t.Helper()
	lab := newPathLab(t, ids...)
	lab.ready(spec.CarrierFeature)
	return &carrierLab{lab, webClient{base: lab.server.URL + "/api/v2", http: lab.server.Client()}.login(t)}
}
func (l *carrierLab) status() carrierView {
	l.t.Helper()
	raw, _ := l.web.call(l.t, "GET /observe/carriers", "", 200)
	for _, secret := range []string{"BEGIN CERTIFICATE", "PRIVATE KEY", "username", "password", "\"secret\"", "\"listeners\""} {
		if bytes.Contains(raw, []byte(secret)) {
			l.t.Fatal("sensitive material in carrier response", secret)
		}
	}
	var out carrierView
	settlementCheck(l.t, json.Unmarshal(raw, &out))
	return out
}
func (l *carrierLab) post(q carrierRequest, code int) []byte {
	l.t.Helper()
	raw, e := json.Marshal(q)
	settlementCheck(l.t, e)
	out, _ := l.web.call(l.t, "POST /observe/carriers", string(raw), code)
	return out
}
func (l *carrierLab) authorize() {
	l.t.Helper()
	list := l.status()
	if len(list.Branches) == 0 {
		l.t.Fatal("no independent carriers")
	}
	for id := range l.nodes {
		local := spec.HealthPermission{Version: 1}
		for _, v := range list.Branches {
			if v.Path.Index(id) >= 0 {
				if v.Path.Validate() != nil {
					l.t.Fatal("invalid permit", v.Path, v.Reasons)
				}
				local.Carriers = append(local.Carriers, v.Path)
			}
		}
		if len(local.Carriers) == 0 {
			continue
		}
		b, e := json.Marshal(local)
		settlementCheck(l.t, e)
		settlementCheck(l.t, os.WriteFile(filepath.Join(l.nodes[id].Driver.DataDir, "network-tests.json"), b, 0600))
	}
	l.ready(spec.CarrierFeature)
	for until := time.Now().Add(47 * time.Second); time.Now().Before(until); {
		list = l.status()
		if !slices.ContainsFunc(list.Branches, func(b carrierBranch) bool { return !b.Runtime || !b.Approved }) {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	for _, current := range list.Branches {
		if !current.Approved || !current.Runtime {
			l.t.Fatalf("unavailable branch %s: approved=%v runtime=%v reasons=%v", current.Name, current.Approved, current.Runtime, current.Reasons)
		}
		l.post(carrierRequest{Action: "enable", Revision: list.Revision, Version: l.status().Version, Signature: current.Signature, Branch: current.ID, Protocol: "tcp", Confirm: true}, 200)
	}
}
func (l *carrierLab) launch(index int, proto, mode string) carrierSummary {
	l.t.Helper()
	list := l.status()
	if len(list.Branches) <= index || !list.Branches[index].Enabled {
		l.t.Fatal("branch unexpectedly disabled")
	}
	chosen := list.Branches[index]
	raw := l.post(carrierRequest{Action: "preview", Branch: chosen.ID, Revision: list.Revision, Version: list.Version, Signature: chosen.Signature, Mode: mode, Protocol: proto, Profile: spec.SpeedProfile{Mbps: 2, Seconds: 1}}, 200)
	var preview struct{ Ticket string }
	settlementCheck(l.t, json.Unmarshal(raw, &preview))
	if preview.Ticket == "" {
		l.t.Fatal("missing approval")
	}
	apply := carrierRequest{Action: "start", Ticket: preview.Ticket, Confirm: true}
	var item carrierSummary
	settlementCheck(l.t, json.Unmarshal(l.post(apply, 200), &item))
	l.post(apply, 409)
	if item.ID == "" || len(item.Steps) != len(chosen.Path.Nodes) {
		l.t.Fatal("wrong activated segment count")
	}
	return item
}
func (l *carrierLab) await(item carrierSummary) carrierSummary {
	l.t.Helper()
	for until := time.Now().Add(46 * time.Second); time.Now().Before(until); {
		state := l.status()
		if len(state.History) > 0 && state.History[0].ID == item.ID {
			return state.History[0]
		}
		time.Sleep(220 * time.Millisecond)
	}
	l.t.Fatal("no final carrier receipt")
	return carrierSummary{}
}
func (l *carrierLab) run(index int, proto, mode string) {
	l.t.Helper()
	item := l.await(l.launch(index, proto, mode))
	if item.Status != "succeeded" {
		l.t.Fatalf("carrier test failed %s: %+v", item.Code, item.Steps)
	}
	if mode == "speed" {
		if item.Upload == nil || item.Download == nil || item.Upload.Bytes < 1 || item.Download.Bytes < 1 {
			l.t.Fatal("missing real transfer")
		}
		l.t.Logf("%s branch %d protocol %s, %d participants, %d/%d bytes, %.2f/%.2f Mbit/s, loss %.1f/%.1f%%, jitter %.2f/%.2f ms",
			item.Transport, index, proto, len(item.Steps), item.Upload.Bytes, item.Download.Bytes, item.Upload.Mbps, item.Download.Mbps, item.Upload.Loss, item.Download.Loss, item.Upload.Jitter, item.Download.Jitter)
	} else {
		l.t.Logf("%s branch %d %s authenticated through %d participants in %d ms", item.Transport, index, proto, len(item.Steps), item.HandshakeMS)
	}
	if l.sent.Load() != 0 {
		l.t.Fatal("carrier test reached a customer destination")
	}
	l.checkFree(index)
}
func (l *carrierLab) checkFree(index int) {
	l.t.Helper()
	p := l.status().Branches[index].Path
	for _, port := range []int{p.Nodes[0].Port, p.Sink} {
		released := false
		for until := time.Now().Add(9 * time.Second); time.Now().Before(until); {
			host := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
			tcp, e := net.Listen("tcp4", host)
			if e == nil {
				udp, err := net.ListenPacket("udp4", host)
				tcp.Close()
				if err == nil {
					udp.Close()
					released = true
					break
				}
			}
			time.Sleep(120 * time.Millisecond)
		}
		if !released {
			l.t.Fatalf("port %d still open", port)
		}
	}
	st, e := l.s.state("", true)
	settlementCheck(l.t, e)
	for _, row := range st.Usage {
		if row.Role != "host" && (row.RX > 0 || row.TX > 0) {
			l.t.Fatal("customer charged for a test")
		}
	}
}
func TestCarrierGOSTIsolated(t *testing.T) {
	l := carrierFixture(t, "a", "via", "x", "y")
	l.c.Templates = []spec.Template{{ID: "gost", Driver: "gost", Protocol: "both", Allow: []string{"127.0.0.1"}, Meter: true, Paths: []spec.Path{{Entry: "a", Hops: []string{"via"}}}, Policy: &spec.ExitPolicy{Strategy: "failover", Exits: []string{"x", "y"}}}}
	st := l.apply()
	if len(st.Plan.Listeners)+len(st.Catalog.Services) != 0 {
		t.Fatal("expected no business rule")
	}
	l.authorize()
	l.run(0, "tcp", "probe")
	l.run(0, "tcp", "speed")
	l.run(1, "udp", "speed")
	test := l.launch(0, "tcp", "speed")
	l.post(carrierRequest{Action: "stop", ID: test.ID}, 200)
	if row := l.await(test); row.Status != "cancelled" {
		t.Fatal("stop failed", row.Status)
	}
	l.checkFree(0)
	l.c.Templates[0].Carrier = "mux-tls"
	l.apply()
	for _, b := range l.status().Branches {
		if b.Enabled || b.Approved || b.Last != nil {
			t.Fatal("previous path contaminated new topology")
		}
	}
	t.Log("stop, temporary sockets, usage and changed-path isolation confirmed")
}

func TestCarrierFXPIsolated(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_FXP") != "yes" {
		t.Skip("trusted FXP required")
	}
	l := carrierFixture(t, "a", "b", "c", "x", "y")
	l.ready(spec.FXPRouteFeature)
	l.c.Templates = []spec.Template{{ID: "fxp", Driver: "fxp-v2udp", Protocol: "both", Allow: []string{"127.0.0.1"}, Meter: true,
		Paths: []spec.Path{{Entry: "a", Hops: []string{"b", "c"}}}, Policy: &spec.ExitPolicy{Strategy: "failover", Exits: []string{"x", "y"}}}}
	l.apply()
	l.authorize()
	l.run(0, "tcp", "speed")
	l.run(1, "udp", "speed")
	job := l.launch(1, "tcp", "speed")
	l.stop["c"]()
	result := l.await(job)
	if result.Status == "succeeded" {
		t.Fatal("unavailable middle hop was bypassed")
	}
	l.checkFree(1)
	t.Log("required transit offline:", result.Code)
}
func TestCarrierStreamIsolated(t *testing.T) {
	if os.Getenv("HOPAXIS_ALLOW_STREAM") != "1" {
		t.Skip("isolated Nginx required")
	}
	l := carrierFixture(t, "a", "x", "y")
	l.ready(spec.StreamFeature)
	const domain = "relay.test"
	ca, e := identity.Authority("temporary lab")
	settlementCheck(t, e)
	leaf, e := ca.Server(domain, domain)
	settlementCheck(t, e)
	req := streamWrite{Action: "save", Name: "carrier", Protocol: "both", Entries: []string{"a"}, Exits: []string{"x", "y"}, SNI: domain,
		Certificate: leaf.Cert + ca.Cert, Key: leaf.Key, Confirm: true}
	var profile streamInfo
	raw, e := json.Marshal(req)
	settlementCheck(t, e)
	body, _ := l.web.call(t, "POST /streams", string(raw), 200)
	settlementCheck(t, json.Unmarshal(body, &profile))
	l.c.Templates = []spec.Template{{ID: "stream", Driver: "nginx", StreamProfile: profile.ID, Protocol: "both", Allow: []string{"127.0.0.1"}, Meter: true, Paths: []spec.Path{{Entry: "a"}}, Policy: &spec.ExitPolicy{Strategy: "failover", Exits: []string{"x", "y"}}}}
	l.apply()
	l.authorize()
	l.run(0, "tcp", "speed")
	l.run(1, "udp", "speed")
}
func TestCarrierForwardxWGIsolated(t *testing.T) {
	if os.Getenv("HOPAXIS_ALLOW_MANAGED_WG") != "1" {
		t.Skip("isolated managed WireGuard required")
	}
	l := carrierFixture(t, "a", "x")
	transport := "wireguard"
	if os.Getenv("HOPAXIS_ALLOW_FORWARDXWG") == "1" {
		transport = "forwardxwg"
		l.ready(spec.ForwardxWGFeature)
	}
	def := wgDefinition{Name: "mesh", MTU: 1320, Transport: transport, Members: []wgMember{
		{Node: "a", Local: netip.MustParseAddr("10.211.44.1"), Listen: 24100, External: 24100, Outer: netip.MustParseAddr("127.0.0.2")},
		{Node: "x", Local: netip.MustParseAddr("10.211.44.2")},
	}, Edges: []wgEdge{{From: "x", To: "a", Ports: []uint16{22002, 22003}}}}
	settlementCheck(t, l.s.db.Update(func(tx *sql.Tx) error {
		_, e := wgChange(tx, wgEdit{Action: "save", Catalog: l.rev, Definition: def, Confirm: true})
		return e
	}))
	l.wait("managed authorization", func(st spec.State) bool {
		cfg, e := loadManagedWG(l.s.db)
		settlementCheck(t, e)
		g := cfg.Networks["mesh"]
		for _, v := range g.Peers {
			if v.State == "failed" {
				t.Fatal(v.Reason)
			}
		}
		return g.ready()
	})
	l.ready("wireguard-v1")
	l.c.Templates = []spec.Template{
		{ID: "mesh-gost", Driver: "gost", Protocol: "both", WireGuard: "mesh", Paths: []spec.Path{{Entry: "x", Hops: []string{"a"}}}, Allow: []string{"127.0.0.1"}, Meter: true},
		{ID: "mesh-reverse", Driver: "gost", Protocol: "both", WireGuard: "mesh", Paths: []spec.Path{{Entry: "a"}}, Allow: []string{"127.0.0.1"}, Meter: true, Policy: &spec.ExitPolicy{Strategy: "reverse", Exits: []string{"x"}, ReversePort: 22003}},
	}
	l.apply()
	l.authorize()
	for i, b := range l.status().Branches {
		t.Log("authorized", b.Path.Template, b.Transport)
		l.run(i, "tcp", "speed")
		l.run(i, "udp", "speed")
	}
}
