package node

import (
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestManagementRelayPathsAndProxyIsolation(t *testing.T) {
	db, err := persist.Open(t.TempDir(), "node", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var proxyCalls atomic.Int32
	denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyCalls.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer denied.Close()
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		_, _ = w.Write([]byte("{}"))
	}))
	defer origin.Close()
	old := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer old.Close()
	n := &Node{db: db, o: Options{ID: "ix", Controller: old.URL}, auth: enrollment{Pin: identity.Fingerprint(origin.Certificate())}, proxy: denied.URL}
	if err := n.transport(); err != nil {
		t.Fatal(err)
	}
	defer func() { n.client.CloseIdleConnections() }()
	primary := spec.ManagementEndpoint{ID: identity.Random(), Endpoint: old.URL}
	backup := spec.ManagementEndpoint{ID: identity.Random(), Endpoint: origin.URL}
	cfg := spec.ManagementRelayConfig{Revision: 1, Paths: []spec.ManagementEndpoint{primary, backup}}
	reply := spec.Reply{ManagementRelay: &cfg}
	n.managementRelayReply(t.Context(), reply)
	if n.managementOrigin() != old.URL {
		t.Fatal("applied unnegotiated route")
	}
	reply.Features = []string{spec.ManagementRelayFeature}
	n.managementRelayReply(t.Context(), reply)
	if n.managementOrigin() != origin.URL || n.managementProxy() != "direct" || n.managementRelay.client.Active != backup.ID || proxyCalls.Load() != 0 {
		t.Fatal("relay did not bypass old proxy")
	}
	if err := n.post(t.Context(), "exchange", struct{}{}, &spec.Reply{}); err != nil {
		t.Fatal(err)
	}
	saved := n.client
	if n.changeProxy(t.Context(), denied.URL) == nil || saved != n.client || proxyCalls.Load() != 0 {
		t.Fatal("changed proxy while using a relay")
	}
	n.managementRelayReply(t.Context(), spec.Reply{Features: reply.Features, ManagementRelay: &spec.ManagementRelayConfig{Revision: 2, Probe: 1, Direct: old.URL}})
	if n.managementOrigin() != origin.URL || saved != n.client || n.managementRelay.clientError != "unreachable" {
		t.Fatal("failed probe changed working connection")
	}
	restarted := &Node{db: db, o: n.o, auth: n.auth, proxy: denied.URL}
	restarted.loadManagementRelay()
	if err := restarted.transport(); err != nil {
		t.Fatal(err)
	}
	defer restarted.client.CloseIdleConnections()
	if restarted.managementOrigin() != origin.URL || restarted.managementProxy() != "direct" {
		t.Fatal("lost approved path on restart")
	}
	if err := restarted.post(t.Context(), "exchange", struct{}{}, &spec.Reply{}); err != nil {
		t.Fatal(err)
	}
	if proxyCalls.Load() != 0 {
		t.Fatal("restarted IX used unrelated proxy")
	}
	n.managementRelayReply(t.Context(), spec.Reply{Features: reply.Features, ManagementRelay: &spec.ManagementRelayConfig{Revision: 3, Probe: 2, Direct: origin.URL}})
	if n.managementOrigin() != origin.URL || len(n.managementRelay.client.Paths) != 0 || n.proxy != "direct" {
		t.Fatal("could not restore direct connection")
	}
	if err := n.changeProxy(t.Context(), "direct"); err != nil {
		t.Fatal("used stale enrollment address", err)
	}
	if n.changeProxy(t.Context(), denied.URL) == nil || proxyCalls.Load() != 1 || n.proxy != "direct" {
		t.Fatal("failed proxy test was applied")
	}
	if err := n.post(t.Context(), "exchange", struct{}{}, &spec.Reply{}); err != nil {
		t.Fatal(err)
	}
}

func TestManagementRelayNegotiationAndPersistence(t *testing.T) {
	db, err := persist.Open(t.TempDir(), "node", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	n := Node{db: db, o: Options{ID: "ix", Controller: "https://127.0.0.1:8"}, client: &http.Client{}}
	first := spec.ManagementEndpoint{ID: identity.Random(), Endpoint: "https://127.0.0.1:29185"}
	second := spec.ManagementEndpoint{ID: identity.Random(), Endpoint: "https://127.0.0.1:29186"}
	n.managementRelay.client = managementRouteState{Paths: []spec.ManagementEndpoint{first, second}, Active: first.ID}
	n.managementRelay.revision = 4
	var r spec.Report
	n.managementRelayReport(&r)
	if r.ManagementRelay != nil || !slices.Contains(r.Status.Drivers, spec.ManagementRelayFeature) || slices.Contains(r.Status.Drivers, spec.ManagementRelayFrontFeature) {
		t.Fatal("feature handshake unsafe")
	}
	n.managementResult(errors.New("temporary connection error"))
	if n.managementOrigin() != second.Endpoint {
		t.Fatal("did not fail over")
	}
	n.managementResult(nil)
	n.features = []string{spec.ManagementRelayFeature}
	var next spec.Report
	n.managementRelayReport(&next)
	if next.ManagementRelay == nil || next.ManagementRelay.Active != second.ID {
		t.Fatal(next)
	}
	n.managementRelayReply(t.Context(), spec.Reply{Diverged: true, Features: n.features, ManagementRelay: &spec.ManagementRelayConfig{Revision: 5}})
	if n.managementOrigin() != second.Endpoint {
		t.Fatal("diverged controller changed management path")
	}
	var restored managementRouteState
	if err := persist.Load(db, managementRelayClientKey, &restored); err != nil || restored.Active != second.ID {
		t.Fatal(restored, err)
	}
}

func TestManagementRelayFailoverRetainsPinAndClientIdentity(t *testing.T) {
	ca, err := identity.Authority("IX transport fixture")
	if err != nil {
		t.Fatal(err)
	}
	roots, err := ca.Root()
	if err != nil {
		t.Fatal(err)
	}
	origin, err := ca.Server("controller", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	controllerCert, err := origin.TLS()
	if err != nil {
		t.Fatal(err)
	}
	csr, key, err := identity.CSR("ix", "")
	if err != nil {
		t.Fatal(err)
	}
	signed, err := ca.Client("ix", csr)
	if err != nil {
		t.Fatal(err)
	}
	pair := identity.Pair{Cert: signed, Key: key}
	ixCert, err := pair.TLS()
	if err != nil {
		t.Fatal(err)
	}
	var primaryCalls, backupCalls, forbiddenCalls atomic.Int32
	serve := func(count *atomic.Int32) *httptest.Server {
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			count.Add(1)
			if len(r.TLS.VerifiedChains) == 0 || identity.Fingerprint(r.TLS.PeerCertificates[0]) != identity.Fingerprint(ixCert.Leaf) {
				t.Error("client key changed or TLS authentication missing")
				w.WriteHeader(403)
				return
			}
			_, _ = w.Write([]byte("{}"))
		}))
		srv.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{controllerCert}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots}
		srv.StartTLS()
		t.Cleanup(srv.Close)
		return srv
	}
	a, b, forbidden := serve(&primaryCalls), serve(&backupCalls), serve(&forbiddenCalls)
	// The second server presents a different key. Reject it before any HTTP
	// request can expose the Node's identity or a management payload.
	wrong := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("client accepted an unpinned server")
	}))
	defer wrong.Close()
	db, err := persist.Open(t.TempDir(), "node", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	one := spec.ManagementEndpoint{ID: identity.Random(), Endpoint: a.URL}
	two := spec.ManagementEndpoint{ID: identity.Random(), Endpoint: b.URL}
	n := Node{db: db, proxy: "direct", o: Options{ID: "ix", Controller: forbidden.URL}, auth: enrollment{ID: "ix", Pin: identity.Fingerprint(controllerCert.Leaf), Pair: pair}}
	if err := n.transport(); err != nil {
		t.Fatal(err)
	}
	defer func() { n.client.CloseIdleConnections() }()
	apply := func(i int64, paths ...spec.ManagementEndpoint) {
		n.managementRelayReply(t.Context(), spec.Reply{Features: []string{spec.ManagementRelayFeature},
			ManagementRelay: &spec.ManagementRelayConfig{Revision: i, Probe: i, Paths: paths}})
	}
	post := func() error { return n.post(t.Context(), "exchange", struct{}{}, &spec.Reply{}) }
	apply(1, one, two)
	if err := post(); err != nil || n.managementOrigin() != a.URL || primaryCalls.Load() < 2 {
		t.Fatal("primary", err)
	}
	a.Close()
	if err := post(); err == nil || n.managementOrigin() != b.URL {
		t.Fatal("primary did not fail over", err)
	}
	if err := post(); err != nil || backupCalls.Load() != 1 {
		t.Fatal("backup lost authenticated transport", err)
	}
	apply(2, spec.ManagementEndpoint{ID: identity.Random(), Endpoint: wrong.URL})
	if err := post(); err != nil || n.managementOrigin() != b.URL {
		t.Fatal("failed pin displaced valid route", err)
	}
	apply(3)
	if forbiddenCalls.Load() != 0 || n.managementOrigin() != b.URL {
		t.Fatal("a withdrawn grant caused direct access")
	}
	b.Close()
	for range 4 {
		if err := post(); err == nil {
			t.Fatal("inactive paths returned success")
		}
	}
	if forbiddenCalls.Load() != 0 {
		t.Fatal("failed paths silently fell back to direct")
	}
}

func TestManagementRelayFailbackAndProtocolBoundaries(t *testing.T) {
	db, err := persist.Open(t.TempDir(), "node", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var up atomic.Bool
	var primaryCalls atomic.Int64
	main := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryCalls.Add(1)
		if !up.Load() {
			w.WriteHeader(503)
		}
	}))
	defer main.Close()
	spare := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer spare.Close()
	n := Node{db: db, o: Options{ID: "ix", Controller: spare.URL}, auth: enrollment{Pin: identity.Fingerprint(main.Certificate())}}
	if err := n.transport(); err != nil {
		t.Fatal(err)
	}
	defer func() { n.client.CloseIdleConnections() }()
	primary := spec.ManagementEndpoint{ID: identity.Random(), Endpoint: main.URL}
	backup := spec.ManagementEndpoint{ID: identity.Random(), Endpoint: spare.URL}
	cfg := spec.ManagementRelayConfig{Revision: 1, Paths: []spec.ManagementEndpoint{primary, backup}}
	reply := spec.Reply{Features: []string{spec.ManagementRelayFeature, spec.ManagementRelayTCPFeature}, ManagementRelay: &cfg}
	apply := func() { n.managementRelayReply(t.Context(), reply) }
	apply()
	if n.managementOrigin() != spare.URL || n.managementRelay.client.Active != backup.ID {
		t.Fatal("backup not active")
	}
	n.managementRelay.primaryProbe = time.Time{}
	apply()
	if primaryCalls.Load() != 1 {
		t.Fatal("probed primary with failback off")
	}
	cfg.Failback = true
	existing := n.client
	apply()
	if n.client != existing || primaryCalls.Load() != 2 || n.managementRelay.clientError != "" {
		t.Fatal("failed probe affected backup")
	}
	up.Store(true)
	apply()
	if n.client != existing || primaryCalls.Load() != 2 {
		t.Fatal("failed probe retried without backoff")
	}
	n.managementRelay.primaryProbe = time.Time{}
	n.managementRelay.retry = time.Time{}
	apply()
	if n.managementRelay.client.Active != primary.ID || primaryCalls.Load() != 3 {
		t.Fatal("primary not restored")
	}
	cfg.Paths[1].Endpoint = "tcp://127.0.0.1:19182"
	apply()
	if n.managementRelay.reportError != "invalid" || n.managementRelay.client.Active != primary.ID {
		t.Fatal("mixed transports accepted")
	}
}

func TestManagementRelayTCPFixedFront(t *testing.T) {
	n := Node{secureLocked: true, o: Options{AllowManagementRelays: true}}
	var report spec.Report
	n.managementRelayReport(&report)
	if !slices.Contains(report.Status.Drivers, spec.ManagementRelayTCPFrontOnly) || slices.Contains(report.Status.Drivers, spec.ManagementRelayTCPFeature) {
		t.Fatal("fixed front must not negotiate TCP client changes")
	}
	report.Status.Drivers = make([]string, spec.MaxNodeCapabilities-1)
	n.managementRelayReport(&report)
	if len(report.Status.Drivers) > spec.MaxNodeCapabilities {
		t.Fatal("driver list exceeded negotiated bound")
	}
}

func TestManagementRelayTCPFailoverRebuildsPinnedClient(t *testing.T) {
	db, e := persist.Open(t.TempDir(), "node", "")
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	n := Node{db: db, o: Options{ID: "ix", Controller: "https://controller.example:9876"}, auth: enrollment{Pin: strings.Repeat("a", 64)}}
	first := spec.ManagementEndpoint{ID: identity.Random(), Endpoint: "tcp://127.0.0.1:12345"}
	second := spec.ManagementEndpoint{ID: identity.Random(), Endpoint: "tcp://127.0.0.1:12346"}
	n.managementRelay.client = managementRouteState{Paths: []spec.ManagementEndpoint{first, second}, Active: first.ID}
	if e = n.transport(); e != nil {
		t.Fatal(e)
	}
	old := n.client
	n.managementResult(errors.New("test outage"))
	if n.client == old || n.managementSecureAddress() != second.Endpoint || n.managementOrigin() != "https://127.0.0.1:12346" || n.managementProxy() != "direct" {
		t.Fatal("old transport retained or switched to TLS during TCP failover")
	}
	n.managementResult(nil)
	n.client.CloseIdleConnections()
	resume := Node{db: db, auth: n.auth, o: n.o}
	resume.loadManagementRelay()
	if resume.managementSecureAddress() != second.Endpoint {
		t.Fatal("confirmed TCP path lost on restart")
	}
}
