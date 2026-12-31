package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/node"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type ixResolver struct {
	phase atomic.Int32
	calls atomic.Int32
}

func (r *ixResolver) LookupNetIP(ctx context.Context, network, name string) ([]netip.Addr, error) {
	r.calls.Add(1)
	if name != "edge.test." {
		return nil, errors.New("unexpected domain")
	}
	phase := r.phase.Load()
	if phase == 1 || (phase == 2 && network == "ip6") {
		return nil, context.DeadlineExceeded
	}
	if phase == 3 {
		return nil, nil
	}
	if network == "ip6" {
		return []netip.Addr{netip.MustParseAddr("2001:db8::1"), netip.MustParseAddr("2001:db8::2")}, nil
	}
	if phase == 2 {
		return []netip.Addr{netip.MustParseAddr("192.0.2.99")}, nil
	}
	return []netip.Addr{netip.MustParseAddr("192.0.2.2"), netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")}, nil
}

func ixUse(s *Server, r *ixResolver) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ix.resolver = r
	for _, v := range s.ix.links {
		v.dnsAt = time.Time{}
	}
	s.ix.signal(false)
}
func ixSnapshot(t *testing.T, s *Server) snapshot {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := current(s.db)
	if err != nil {
		t.Fatal(err)
	}
	return cur
}
func ixLinkFor(t *testing.T, c spec.Catalog, to string) planner.IXLink {
	t.Helper()
	for _, e := range planner.AutomaticIX(c) {
		if e.To == to {
			return e
		}
	}
	t.Fatal("missing IX", to)
	return planner.IXLink{}
}

func TestIXDNSAutomaticPersistence(t *testing.T) {
	opt := Options{DataDir: t.TempDir(), Password: "testing-credential-2026", Version: "dev"}
	s, err := Open(opt)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if s != nil {
			s.Close()
		}
	}()
	r := &ixResolver{}
	ixUse(s, r)
	c := spec.Catalog{
		Nodes: []spec.Node{{ID: "edge", Address: "edge.test"}, {ID: "v4", Address: "192.0.2.10", Pool: "26000"}, {ID: "v6", Address: "2001:db8::9", Pool: "26000"}},
		Templates: []spec.Template{
			{ID: "four", Driver: "native", Protocol: "tcp", Allow: []string{"0.0.0.0/0"}, Paths: []spec.Path{{Entry: "edge", Hops: []string{"v4"}}}},
			{ID: "six", Driver: "native", Protocol: "tcp", Allow: []string{"0.0.0.0/0"}, Paths: []spec.Path{{Entry: "edge", Hops: []string{"v6"}}}},
		},
	}
	a, b := ixLinkFor(t, c, "v4"), ixLinkFor(t, c, "v6")
	p, err := s.preview("admin", 0, c, nil)
	if err != nil || r.calls.Load() != 0 {
		t.Fatal(err, "preview performed DNS")
	}
	if _, err = s.apply("admin", p.ID); err != nil {
		t.Fatal(err)
	}
	check := func(v4 []string) bool {
		snap := ixSnapshot(t, s)
		return snap.Revision == 1 && slices.Equal(snap.Plan.IXSources[a.Key], v4) && slices.Equal(snap.Plan.IXSources[b.Key], []string{"2001:db8::1", "2001:db8::2"})
	}
	accessAwait(t, "all A and AAAA", func() bool { return check([]string{"192.0.2.1", "192.0.2.2"}) })
	stale, err := s.preview("admin", 1, c, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.phase.Store(2)
	ixUse(s, r)
	accessAwait(t, "new A and old AAAA", func() bool { return check([]string{"192.0.2.99"}) })
	if _, err = s.apply("admin", stale.ID); err == nil {
		t.Fatal("stale preview succeeded")
	}
	for _, phase := range []int32{1, 3} {
		r.phase.Store(phase)
		n := r.calls.Load()
		ixUse(s, r)
		accessAwait(t, "failed refresh", func() bool { return r.calls.Load() >= n+2 })
		if !check([]string{"192.0.2.99"}) {
			t.Fatal("failed lookup dropped last good answers")
		}
	}
	if e := s.Close(); e != nil {
		t.Fatal(e)
	}
	s, err = Open(opt)
	if err != nil {
		t.Fatal(err)
	}
	ixUse(s, r)
	if !check([]string{"192.0.2.99"}) {
		t.Fatal("restart lost answers")
	}
	c.Nodes[0].EgressIP = "192.0.2.8"
	c.Templates = c.Templates[:1]
	submit(t, s, c, 1)
	if len(ixSnapshot(t, s).Plan.IXSources) > 0 {
		t.Fatal("manual mode kept obsolete grants")
	}
	err = s.db.Update(func(tx *sql.Tx) error {
		return applyIX(tx, "v4", ixBook{a.Key: {From: "edge", To: "v4", DNS: []string{"192.0.2.3"}}})
	})
	if err == nil {
		t.Fatal("old answer survived template removal")
	}
}

func TestIXAuthenticatedSourceFlow(t *testing.T) {
	s, c := fixture(t)
	r := &ixResolver{}
	ixUse(s, r)
	server := httptest.NewUnstartedServer(s.Handler())
	server.TLS = testTLSConfig(t, s)
	server.StartTLS()
	defer func() { s.CloseManagementEvents(); server.Close() }()
	listen := func() net.Listener {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		return ln
	}
	echo, entry, ix1, ix2 := listen(), listen(), listen(), listen()
	addr := entry.Addr().String()
	port := func(l net.Listener) int { return l.Addr().(*net.TCPAddr).Port }
	c.Nodes[0].Address, c.Nodes[0].Bind = "edge.test", "127.0.0.1"
	c.Nodes[1].Address, c.Nodes[1].Bind, c.Nodes[1].Pool = "127.0.0.1", "127.0.0.1", fmt.Sprintf("%d,%d", port(ix1), port(ix2))
	go func() {
		for {
			conn, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { defer conn.Close(); io.Copy(conn, conn) }()
		}
	}()
	base := submit(t, s, c, 1)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 2)
	started := 0
	defer func() {
		cancel()
		for range started {
			if e := <-done; e != nil {
				t.Error(e)
			}
		}
	}()
	for _, id := range []string{"a", "ix"} {
		reg, err := s.registration(id, false)
		if err != nil {
			t.Fatal(err)
		}
		opt := node.Options{ID: id, Controller: server.URL, Fingerprint: s.Fingerprint(), TokenFile: filepath.Join(t.TempDir(), "token"), Version: "dev", Driver: driver.Options{DataDir: t.TempDir()}}
		if err = os.WriteFile(opt.TokenFile, []byte(reg["token"].(string)), 0600); err != nil {
			t.Fatal(err)
		}
		started++
		go func() { done <- node.Run(ctx, opt) }()
	}
	accessAwait(t, "both nodes", func() bool {
		v, err := s.state("", true)
		return err == nil && len(v.Nodes) == 2 && v.Nodes[0].Online && v.Nodes[1].Online && slices.Contains(v.Nodes[0].Drivers, spec.IXFeature) && slices.Contains(v.Nodes[1].Drivers, spec.IXFeature)
	})
	ix1.Close()
	ix2.Close()
	c.Templates = []spec.Template{{ID: "tpl", Name: "广州入口", Driver: "native", Protocol: "tcp", Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}}}
	base = submit(t, s, c, base.Revision)
	edge := ixLinkFor(t, c, "ix")
	var first []string
	accessAwait(t, "authenticated peer plus all A", func() bool {
		first = ixSnapshot(t, s).Plan.IXSources[edge.Key]
		return slices.Equal(first, []string{"127.0.0.1", "192.0.2.1", "192.0.2.2"})
	})
	c.Services = []spec.Service{{ID: "web", TemplateID: "tpl", Port: port(entry), Target: echo.Addr().String()}}
	entry.Close()
	job := submit(t, s, c, base.Revision)
	check := func() bool {
		conn, err := net.DialTimeout("tcp4", addr, 350*time.Millisecond)
		if err != nil {
			return false
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(time.Second))
		if _, err = conn.Write([]byte("echo")); err != nil {
			return false
		}
		var buf [4]byte
		_, err = io.ReadFull(conn, buf[:])
		return err == nil && string(buf[:]) == "echo"
	}
	accessAwait(t, "business echo", func() bool { return ixSnapshot(t, s).Revision == job.Revision && check() })
	checkRouteTelemetry(t, s, job.Revision)
	before := ixSnapshot(t, s)
	r.phase.Store(2)
	ixUse(s, r)
	accessAwait(t, "automatic DNS update", func() bool {
		snap := ixSnapshot(t, s)
		return snap.Revision > before.Revision && slices.Equal(snap.Plan.IXSources[edge.Key], []string{"127.0.0.1", "192.0.2.99"})
	})
	snap := ixSnapshot(t, s)
	if !ixAllowOnly(before.Plan, snap.Plan, "ix") || !check() {
		t.Fatal("ACL changed other routing or failed to forward")
	}
	for _, l := range snap.Plan.Listeners {
		if l.NodeID == "ix" && !slices.Equal(l.Allow, []string{"127.0.0.1/32", "192.0.2.99/32"}) {
			t.Fatal(l.Allow)
		}
	}
	r.phase.Store(1)
	ixUse(s, r)
	accessAwait(t, "DNS failure", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		v := s.ix.links[edge.Key]
		return v != nil && v.dnsFailed
	})
	if !check() || ixSnapshot(t, s).Revision != snap.Revision {
		t.Fatal("failed refresh disrupted traffic")
	}
	st, err := s.state("", true)
	if err != nil || len(st.History) == 0 || !strings.Contains(st.History[0].Actor, ixActor) {
		t.Fatal("missing audit", err)
	}
}

func TestIXInlineDraftAndRollback(t *testing.T) {
	s, c := fixture(t)
	r := &ixResolver{}
	ixUse(s, r)
	c.Nodes[0].Address = "edge.test"
	c.Nodes[1].Address = "127.0.0.1"
	rev := submit(t, s, c, 1).Revision
	a, b := join(t, s, "a"), join(t, s, "ix")
	c.Templates = []spec.Template{{ID: "tpl", Driver: "native", Paths: []spec.Path{{Entry: "a", Hops: []string{"ix"}}}, Allow: []string{"192.0.2.55"}, Protocol: "tcp"}}
	c.Services = []spec.Service{{ID: "svc", TemplateID: "tpl", Port: 19090, Target: "192.0.2.122:443"}}
	edge := ixLinkFor(t, c, "ix")
	p, err := s.preview("admin", rev, c, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ixSnapshot(t, s).Plan.IXSources) > 0 || len(p.Plan.IXSources[edge.Key]) != 2 {
		t.Fatal("draft became live or did not include A records")
	}
	if _, err = s.apply("admin", p.ID); err != nil {
		t.Fatal(err)
	}
	ack := func(id string, last *spec.Assignment, refuse int64) *spec.Assignment {
		t.Helper()
		st := spec.Report{Status: spec.NodeStatus{ID: id, Drivers: []string{"native"}}, Rejected: refuse}
		if last != nil {
			st.Applied, st.Operation, st.Status.Revision = last.Generation, last.Operation, last.Revision
		}
		if refuse != 0 {
			st.Status.Error = "fixture failed"
		}
		peer := a
		if id == "ix" {
			peer = b
		}
		reply, e := s.exchange(peer, st)
		if e != nil {
			t.Fatal(e)
		}
		return reply.Target
	}
	ix := ack("ix", nil, 0)
	if ix == nil || !slices.Equal(ix.Listeners[0].Allow, []string{"192.0.2.1/32", "192.0.2.2/32"}) {
		t.Fatal(ix)
	}
	ack("ix", ix, 0)
	en := ack("a", nil, 0)
	if en == nil || !slices.Equal(en.Listeners[0].Allow, []string{"192.0.2.55/32"}) {
		t.Fatal(en)
	}
	ack("a", en, 0)
	before := ixSnapshot(t, s)
	if len(before.Plan.IXSources[edge.Key]) != 2 {
		t.Fatal("missing DNS after apply")
	}
	if err = guardRollback(s.db, "v2.7.1"); err == nil || !strings.Contains(err.Error(), "域名中转") {
		t.Fatal("legacy rollback", err)
	}
	if err = guardRollback(s.db, "v2.8.0"); err != nil {
		t.Fatal(err)
	}
	web := testConsole(t, s)
	web.call(t, "GET /ix-sources?node=a", "", 401)
	admin := web.login(t)
	data, _ := admin.call(t, "GET /ix-sources?template=tpl", "", 200)
	if !strings.Contains(string(data), "192.0.2.2") || strings.Contains(string(data), "FromKey") {
		t.Fatal(string(data))
	}
	admin.call(t, "GET /ix-sources?template=missing", "", 404)
	admin.call(t, "GET /ix-sources", "", 400)
	admin.call(t, "GET /ix-sources?node=a&template=tpl", "", 400)
	r.phase.Store(2)
	ixUse(s, r)
	var update *spec.Assignment
	accessAwait(t, "automatic ACL proposal", func() bool { update = ack("ix", ix, 0); return update != nil })
	if !slices.Equal(update.Listeners[0].Allow, []string{"192.0.2.99/32"}) {
		t.Fatal(update)
	}
	back := ack("ix", ix, update.Generation)
	if back == nil || !slices.Equal(back.Listeners[0].Allow, ix.Listeners[0].Allow) {
		t.Fatal("failed update did not compensate")
	}
	ack("ix", back, 0)
	after := ixSnapshot(t, s)
	if before.Revision != after.Revision || !slices.Equal(before.Plan.IXSources[edge.Key], after.Plan.IXSources[edge.Key]) {
		t.Fatal("failed rollout leaked authorization")
	}
}

func TestIXBadReceiptsNeverGrant(t *testing.T) {
	e := planner.IXLink{Key: "key", From: "a", To: "b", Host: "192.0.2.3", Bind: "0.0.0.0"}
	v := &ixState{edge: e, want: ixRecord{From: "a", To: "b"}}
	proofs := []string{strings.Repeat("1", 64), strings.Repeat("2", 64), strings.Repeat("3", 64)}
	receipt := spec.IXReport{ID: "x", Phase: "done", Proofs: proofs, Sources: []string{"192.0.2.4", "192.0.2.4", "192.0.2.5"}}
	if !validIXResult(&receipt, e, true) || validIXResult(&receipt, e, false) {
		t.Fatal("wrong receipt shape")
	}
	for _, ip := range []string{"::1", "0.0.0.0", "127.0.0.1", "169.254.0.1", "::ffff:192.0.2.4", "192.0.2.0/24"} {
		receipt.Sources[0] = ip
		if validIXResult(&receipt, e, true) {
			t.Fatalf("accepted %s", ip)
		}
	}
	receipt.Sources[0] = "192.0.2.4"
	for _, tc := range []string{"stale", "wrong-peer", "wrong-proof", "early", "wrong-id"} {
		s := &Server{}
		f := &ixFlight{link: v, ready: tc != "early", fromKey: "af", toKey: "bf", receive: spec.IXCommand{ID: "x", Expires: time.Now().Add(time.Second)}}
		s.ix.busy = map[string]*ixFlight{"a": f, "b": f}
		nodeReport := spec.Report{Status: spec.NodeStatus{ID: "b", Drivers: []string{spec.IXFeature}}, IX: &receipt}
		key := "bf"
		if tc == "stale" {
			s.ix.epoch.Add(1)
		}
		if tc == "wrong-peer" {
			key = "wrong"
		}
		s.ixExchange(nodeReport, &spec.Reply{}, key, time.Now())
		result := spec.IXReport{ID: "x", Phase: "done", Proofs: slices.Clone(proofs)}
		if tc == "wrong-proof" {
			result.Proofs[2] = strings.Repeat("7", 64)
		}
		if tc == "wrong-id" {
			result.ID = "old"
		}
		nodeReport.Status.ID, nodeReport.IX = "a", &result
		s.ixExchange(nodeReport, &spec.Reply{}, "af", time.Now())
		if len(v.want.Peer) > 0 {
			t.Fatal("unauthorized", tc)
		}
	}
}
