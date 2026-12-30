package control

import (
	"context"
	"database/sql"
	"encoding/json"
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

	"github.com/Loong1996/HopAxis/v2/internal/access"
	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/node"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const testAccessName = "edge.customer.test"

type accessResolver struct{ phase atomic.Int32 }

func (q *accessResolver) LookupNetIP(_ context.Context, network, name string) ([]netip.Addr, error) {
	if name != testAccessName+"." {
		return nil, errors.New("unexpected lookup")
	}
	phase := q.phase.Load()
	if phase == 1 || network == "ip6" && phase == 2 {
		return nil, context.DeadlineExceeded
	}
	if network == "ip6" {
		return []netip.Addr{netip.MustParseAddr("::1"), netip.MustParseAddr("2001:db8::2")}, nil
	}
	if phase == 2 {
		return []netip.Addr{netip.MustParseAddr("192.0.2.1")}, nil
	}
	return []netip.Addr{netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("127.0.0.1")}, nil
}
func accessGroupFixture() []spec.AccessGroup {
	return []spec.AccessGroup{{ID: "home", Name: "动态白名单", Default: "deny", Rules: []spec.AccessRule{{Action: "allow", Sources: []string{testAccessName}}}}}
}
func setAccessResolver(s *Server, r access.Resolver) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.access.resolver = r
}
func accessAwait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(24 * time.Second); time.Now().Before(deadline); {
		if ok() {
			return
		}
		time.Sleep(65 * time.Millisecond)
	}
	t.Fatal("timeout waiting for " + what)
}
func accessStatusRecord(s *Server) access.Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.access.records[testAccessName]
}
func accessForce(s *Server) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.access.force[testAccessName] = true
	s.access.notify()
}

func TestAccessControllerVersionAndPrivacy(t *testing.T) {
	s, c := fixture(t)
	setAccessResolver(s, &accessResolver{})
	base := testConsole(t, s)
	base.call(t, "GET /access", "", 401)
	admin := base.login(t)
	admin.call(t, "POST /access/refresh", `{"revision":1,"name":"unknown.customer.test"}`, 404)
	c.AccessGroups = accessGroupFixture()
	if _, e := s.preview("key:limited", 1, c, nil); e == nil {
		t.Fatal("API key changed shared policies")
	}
	save := submit(t, s, c, 1)
	accessAwait(t, "first cached lookup", func() bool { return accessStatusRecord(s).IPv6.Success > 0 })
	raw, _ := admin.call(t, "GET /access", "", 200)
	if !strings.Contains(string(raw), testAccessName) || !strings.Contains(string(raw), "2001:db8::2") {
		t.Fatal("missing resolver state")
	}
	body, _ := json.Marshal(map[string]any{"ip": "127.0.0.1", "group": c.AccessGroups[0]})
	raw, _ = admin.call(t, "POST /access/check", string(body), 200)
	if !strings.Contains(string(raw), `"allow":true`) {
		t.Fatal(string(raw))
	}
	base.call(t, "POST /access/check", string(body), 401)
	admin.call(t, "POST /access/check", `{"ip":"localhost"}`, 422)
	admin.call(t, "POST /access/refresh", fmt.Sprintf(`{"name":%q,"revision":%d,"forget":"ipv6"}`, testAccessName, save.Revision), 422)

	// A legacy submission that omits optional collections cannot erase groups.
	old := c
	old.AccessGroups = nil
	old.Nodes[0].Name = "changed"
	submitted, _ := json.Marshal(map[string]any{"revision": save.Revision, "catalog": old})
	raw, _ = admin.call(t, "POST /plans", string(submitted), 200)
	var preview spec.Preview
	if err := json.Unmarshal(raw, &preview); err != nil {
		t.Fatal(err)
	}
	admin.call(t, "POST /plans/"+preview.ID+"/apply", "{}", 200)
	cur, err := current(s.db)
	if err != nil || len(cur.Catalog.AccessGroups) != 1 {
		t.Fatal("lost policy", err)
	}
	peer := join(t, s, "a")
	c = cur.Catalog
	c.Templates = []spec.Template{{ID: "t", Driver: "native", Protocol: "tcp", Paths: []spec.Path{{Entry: "a"}}, AccessGroup: "home"}}
	c.Services = []spec.Service{{ID: "test", Port: 20428, Target: "203.0.113.5:80", TemplateID: "t"}}
	p, err := s.preview("admin", cur.Revision, c, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.apply("admin", p.ID); err == nil || !strings.Contains(err.Error(), "规则组") {
		t.Fatal("accepted legacy Node", err)
	}
	_, err = s.exchange(peer, spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{"native", spec.AccessFeature}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.apply("admin", p.ID); err != nil {
		t.Fatal(err)
	}
	reply, err := s.exchange(peer, spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{"native", spec.AccessFeature}}})
	if err != nil || reply.Target == nil || reply.AccessDNS == nil || len(reply.AccessDNS.Answers) != 1 || len(reply.Target.AccessGroups) != 1 {
		t.Fatal("expected revision-scoped answer", err)
	}
	a := reply.Target
	report := spec.Report{Operation: a.Operation, Applied: a.Generation, Status: spec.NodeStatus{ID: "a", Revision: a.Revision, Drivers: []string{"native", spec.AccessFeature}}, AccessDigest: access.Digest(reply.AccessDNS)}
	reply, err = s.exchange(peer, report)
	if err != nil || reply.AccessDNS != nil {
		t.Fatal("stable DNS was retransmitted", err)
	}
	report.AccessDigest = ""
	reply, err = s.exchange(peer, report)
	if err != nil || reply.AccessDNS == nil {
		t.Fatal("missing unacknowledged snapshot", err)
	}
	if _, e := s.preview("admin", a.Revision, spec.Catalog{Nodes: c.Nodes, Services: c.Services, Templates: c.Templates}, nil); e == nil {
		t.Fatal("deleted referenced group")
	}
	c.Templates[0].AccessGroup = ""
	c.Templates[0].Allow = []string{"127.0.0.1"}
	c.AccessGroups = nil
	submit(t, s, c, a.Revision)
	reply, err = s.exchange(peer, report)
	if err != nil || reply.Target == nil || reply.AccessDNS != nil || len(reply.Target.AccessGroups) != 0 {
		t.Fatal("old DNS was sent to new listener", err)
	}
	report.Applied, report.Operation, report.Status.Revision = reply.Target.Generation, reply.Target.Operation, reply.Target.Revision
	if _, err = s.exchange(peer, report); err != nil {
		t.Fatal(err)
	}
	if e := persist.Load(s.db, accessPrefix+testAccessName, &access.Record{}); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal("deleted address retained", e)
	}
}

func TestAccessPersistedOnControllerAndNode(t *testing.T) {
	opt := Options{DataDir: t.TempDir(), Password: "testing-credential-2026", Version: "dev"}
	s, err := Open(opt)
	if err != nil {
		t.Fatal(err)
	}
	resolver := &accessResolver{}
	setAccessResolver(s, resolver)
	server := httptest.NewUnstartedServer(s.Handler())
	server.TLS = testTLSConfig(t, s)
	server.StartTLS()
	defer func() {
		if s != nil {
			s.CloseManagementEvents()
			server.Close()
			s.Close()
		}
	}()
	listen := func() net.Listener {
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { l.Close() })
		return l
	}
	echo, entry := listen(), listen()
	go func() {
		for {
			c, e := echo.Accept()
			if e != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	addr := entry.Addr().String()
	port := entry.Addr().(*net.TCPAddr).Port
	c := spec.Catalog{Nodes: []spec.Node{{ID: "edge", Address: "127.0.0.1", Bind: "127.0.0.1"}}, AccessGroups: accessGroupFixture()}
	base := submit(t, s, c, 0)
	reg, e := s.registration("edge", false)
	if e != nil {
		t.Fatal(e)
	}
	opts := node.Options{ID: "edge", Controller: server.URL, Fingerprint: s.Fingerprint(), TokenFile: filepath.Join(t.TempDir(), "token"), Version: "dev", Driver: driver.Options{DataDir: t.TempDir()}}
	if err = os.WriteFile(opts.TokenFile, []byte(reg["token"].(string)), 0600); err != nil {
		t.Fatal(err)
	}
	start := func() func() {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- node.Run(ctx, opts) }()
		return func() {
			cancel()
			if e := <-done; e != nil {
				t.Error(e)
			}
		}
	}
	stop := start()
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	accessAwait(t, "online", func() bool {
		st, err := s.state("", true)
		return err == nil && len(st.Nodes) == 1 && st.Nodes[0].Online && slices.Contains(st.Nodes[0].Drivers, spec.AccessFeature) && accessStatusRecord(s).IPv4.Success > 0
	})
	entry.Close()
	c.Templates = []spec.Template{{ID: "t", Driver: "native", Protocol: "tcp", Paths: []spec.Path{{Entry: "edge"}}, AccessGroup: "home"}}
	c.Services = []spec.Service{{ID: "echo", Port: port, TemplateID: "t", Target: echo.Addr().String()}}
	job := submit(t, s, c, base.Revision)
	check := func() bool {
		conn, e := net.DialTimeout("tcp4", addr, 500*time.Millisecond)
		if e != nil {
			return false
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(time.Second))
		if _, e = conn.Write([]byte("ok")); e != nil {
			return false
		}
		var buf [2]byte
		_, e = io.ReadFull(conn, buf[:])
		return e == nil && string(buf[:]) == "ok"
	}
	synced := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		d := s.access.deliveries["edge"]
		return d != nil && d.confirmed
	}
	accessAwait(t, "initial exchange", func() bool { return synced() && check() })
	resolver.phase.Store(2)
	accessForce(s)
	accessAwait(t, "new A, stale AAAA", func() bool {
		r := accessStatusRecord(s)
		return len(r.IPv4.IPs) == 1 && r.IPv6.Error == "timeout" && len(r.IPv6.IPs) == 2 && synced() && !check()
	})
	resolver.phase.Store(0)
	accessForce(s)
	accessAwait(t, "DNS recovery", func() bool { return synced() && check() })
	resolver.phase.Store(1)
	accessForce(s)
	accessAwait(t, "outage", func() bool { return accessStatusRecord(s).IPv4.Error == "timeout" && check() })
	if st, err := s.state("", true); err != nil || st.Revision != job.Revision {
		t.Fatal("DNS caused catalog churn", err)
	}
	s.CloseManagementEvents()
	server.Close()
	if !check() {
		t.Fatal("forwarding stopped with controller")
	}
	stop()
	stop = nil
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	s = nil
	stop = start()
	accessAwait(t, "offline node restart", check)
	restored, err := Open(opt)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	setAccessResolver(restored, resolver)
	accessAwait(t, "controller cache restore", func() bool { return slices.Contains(accessStatusRecord(restored).IPv4.IPs, "127.0.0.1") })
	if !check() {
		t.Fatal("server cache restart")
	}
}

func TestAccessCustomerDestinations(t *testing.T) {
	f := newInventorySite(t)
	cur, _ := selfCurrent(t, f)
	c := cur.Catalog
	c.AccessGroups = []spec.AccessGroup{
		{ID: "entry-private", Name: "入口客户", Default: "deny", Rules: []spec.AccessRule{{Action: "allow", Sources: []string{"10.1.0.1"}}}},
		{ID: "destination-private", Name: "仅广东电信", Default: "deny", Rules: []spec.AccessRule{{Action: "allow", Regions: []string{"CN-GD"}, Operators: []string{"telecom"}, ASNs: []int64{4134}}}},
	}
	c.Templates[0].Allow = nil
	c.Templates[0].AccessGroup = c.AccessGroups[0].ID
	submit(t, f.Server, c, cur.Revision)
	cur, rec := selfCurrent(t, f)
	g := testCustomerGrant()
	g.AddressMode = "group"
	g.TargetGroup = "destination-private"
	g.Addresses = nil
	g.Domains = []string{"customer.example"}
	g.MaxTargets = 1 // a native chain cannot pool destinations
	if err := g.validate(c); err != nil {
		t.Fatal(err)
	}
	capabilities := []string{"native", spec.SelfTargetFeature, "limits-v1", "transport-v1", "targets-v1"}
	for _, id := range []string{"a", "ix"} {
		_, err := f.exchange(f.peers[id], spec.Report{Status: spec.NodeStatus{ID: id, Drivers: capabilities}})
		settlementCheck(t, err)
	}
	grant := selfCommand{Action: "grant", Account: f.user, Grant: &g, Version: rec.Version, Revision: cur.Revision}
	inventoryPost(t, f.admin, "/selfservice", grant, 409)
	capabilities = append(capabilities, spec.AccessFeature)
	for _, id := range []string{"a", "ix"} {
		_, err := f.exchange(f.peers[id], spec.Report{Status: spec.NodeStatus{ID: id, Drivers: capabilities}})
		settlementCheck(t, err)
	}
	inventoryPost(t, f.admin, "/selfservice", grant, 200)
	cur, rec = selfCurrent(t, f)
	err := guardAccessRemoval(f.db, c, spec.Catalog{AccessGroups: c.AccessGroups[:1]})
	if err == nil {
		t.Fatal("deleted group with live manual grant")
	}
	body, _ := f.alice.call(t, "GET /portal/selfservice", "", 200)
	for _, secret := range []string{"entry-private", "destination-private", "仅广东电信", "CN-GD", "target_access_group"} {
		if strings.Contains(string(body), secret) {
			t.Fatal("portal leaked private access policy", secret)
		}
	}
	for i, host := range []string{"10.1.0.1", "8.8.8.8", "invalid.example", "2400:3200::1", "127.0.0.1", "202.96.128.86"} {
		cmd := selfCommand{Account: f.user, Action: "create", Version: rec.Version, Revision: cur.Revision, Source: "manual",
			Template: selfHandle(f.user, "t", "tpl"), Name: "客户自填落地", DestinationMode: "custom", TargetHost: host, TargetPort: 443, Protocol: "tcp", Port: 21000, Key: fmt.Sprintf("local-access-command-%d", i)}
		if i < 5 {
			inventoryPost(t, f.alice, "/portal/selfservice", cmd, 422)
			continue
		}
		cmd.TargetPort = 9001
		inventoryPost(t, f.alice, "/portal/selfservice", cmd, 422)
		cmd.TargetPort = 443
		inventoryPost(t, f.alice, "/portal/selfservice", cmd, 200)
	}
	for _, id := range []string{"ix", "a"} {
		r := spec.Report{Status: spec.NodeStatus{ID: id, Drivers: capabilities}}
		reply, err := f.exchange(f.peers[id], r)
		settlementCheck(t, err)
		next := reply.Target
		if next == nil || len(next.AccessGroups) != 1 || len(next.Listeners) != 1 {
			t.Fatal("incorrect scope", id, next)
		}
		l := next.Listeners[0]
		if id == "ix" {
			if l.AccessGroup != "" || l.SelfTargets == nil || l.SelfTargets.AccessGroup != "destination-private" || l.SelfTargets.Public || len(l.SelfTargets.Ranges) > 0 || l.SelfTargets.AccessRevision == "" || !slices.Equal(l.Allow, []string{"10.1.0.1/32"}) {
				t.Fatal("egress ACL must keep previous-hop admission", l)
			}
		} else if l.AccessGroup != "entry-private" || l.SelfTargets != nil || len(l.Allow) != 0 {
			t.Fatal("source group and destination policy crossed", l)
		}
		r.Applied, r.Operation, r.Status.Revision = next.Generation, next.Operation, next.Revision
		_, err = f.exchange(f.peers[id], r)
		settlementCheck(t, err)
	}
	cur, _ = selfCurrent(t, f)
	if e := guardRollback(f.db, "v2.3.0"); e == nil {
		t.Fatal("controller downgrade accepted")
	}
	var checks maintenanceChecks
	for _, id := range []string{"ix", "a"} {
		if e := checkMaintenanceVersion(f.db, id, "v2.3.0", &checks); e == nil {
			t.Fatal("node downgrade accepted", id)
		}
	}
	if e := checkMaintenanceVersion(f.db, "other", "v2.3.0", &checks); e != nil {
		t.Fatal(e)
	}
	if cur.Catalog.Services[0].Self.Policy.AccessRevision != "" {
		t.Fatal("stored materialized revision instead of live reference")
	}
	cur.Catalog.AccessGroups[1].Rules[0].Regions = []string{"CN-JS"}
	change, err := f.preview("admin", cur.Revision, cur.Catalog, nil)
	if err != nil || !slices.Equal(change.Plan.Order, []string{"ix"}) {
		t.Fatal("only the final egress must change", change.Plan.Order, err)
	}
}

func TestAccessFamilyClearAndRefresh(t *testing.T) {
	s, c := fixture(t)
	s.stop()
	s.workers.Wait()
	resolver := &accessResolver{}
	setAccessResolver(s, resolver)
	c.AccessGroups = accessGroupFixture()
	job := submit(t, s, c, 1)
	now := time.Now().Add(-time.Hour)
	s.accessBatch(t.Context(), now)
	resolver.phase.Store(1)
	s.accessBatch(t.Context(), now.Add(time.Minute))
	failed := accessStatusRecord(s)
	if failed.IPv4.Error != "timeout" || failed.IPv6.Error != "timeout" || len(failed.IPv4.IPs) != 2 || len(failed.IPv6.IPs) != 2 {
		t.Fatal(failed)
	}
	admin := testConsole(t, s).login(t)
	request := map[string]any{"revision": job.Revision, "name": testAccessName, "confirm": true, "checked": failed.Checked - 1, "forget": "ipv4"}
	inventoryPost(t, admin, "/access/refresh", request, 409)
	request["checked"] = failed.Checked
	inventoryPost(t, admin, "/access/refresh", request, 200)
	var stored access.Record
	if err := persist.Load(s.db, accessPrefix+testAccessName, &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored.IPv4.IPs) != 0 || !slices.Equal(stored.IPv6.IPs, failed.IPv6.IPs) {
		t.Fatal(stored)
	}
	resolver.phase.Store(0)
	inventoryPost(t, admin, "/access/refresh", map[string]any{"revision": job.Revision, "name": testAccessName}, 200)
	if !s.access.force[testAccessName] {
		t.Fatal("refresh not queued")
	}
	s.accessBatch(t.Context(), now.Add(61*time.Second))
	got := accessStatusRecord(s)
	if got.IPv4.Error != "" || got.IPv6.Error != "" || len(got.IPv4.IPs) != 2 || len(got.IPv6.IPs) != 2 {
		t.Fatal(got)
	}
}

type slowAccessLookup struct{ started, release chan struct{} }

func (f slowAccessLookup) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	if network == "ip4" {
		close(f.started)
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-f.release:
		if network == "ip4" {
			return []netip.Addr{netip.MustParseAddr("203.0.113.8")}, nil
		}
		return nil, &net.DNSError{IsNotFound: true}
	}
}
func TestAccessDropsLateAnswerAfterRemoval(t *testing.T) {
	s, c := fixture(t)
	s.stop()
	s.workers.Wait()
	r := slowAccessLookup{make(chan struct{}), make(chan struct{})}
	setAccessResolver(s, r)
	c.AccessGroups = accessGroupFixture()
	first := submit(t, s, c, 1)
	done := make(chan struct{})
	go func() { defer close(done); s.accessBatch(t.Context(), time.Now()) }()
	select {
	case <-r.started:
	case <-time.After(3 * time.Second):
		t.Fatal("resolver did not start")
	}
	c.AccessGroups = nil
	remove := submit(t, s, c, first.Revision)
	c.AccessGroups = accessGroupFixture()
	submit(t, s, c, remove.Revision)
	close(r.release)
	<-done
	var record access.Record
	if e := persist.Load(s.db, accessPrefix+testAccessName, &record); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal("late answer reintroduced after removal", record, e)
	}
}
