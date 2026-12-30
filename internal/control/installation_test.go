package control

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/node"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestInstallTraceNeverAuthenticates(t *testing.T) {
	s, _ := fixture(t)
	guest := testConsole(t, s)
	guest.call(t, "GET /installation-config", "", 401)
	admin := guest.login(t)
	b, _ := admin.call(t, "GET /installation-config", "", 200)
	var info struct{ Trace, Program string }
	if json.Unmarshal(b, &info) != nil || len(info.Trace) != 32 || !strings.Contains(info.Program, "#HA_JOIN") {
		t.Fatal("missing loader")
	}
	for _, phase := range []string{"download", "verify", "install", "start", "enroll", "online"} {
		resp, err := guest.http.Post(guest.base+"/installation-stage", "text/plain", strings.NewReader(info.Trace+" "+phase))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 204 {
			t.Fatal(resp.Status)
		}
		guest.call(t, "GET /installation-stage/"+info.Trace, "", 401)
		data, _ := admin.call(t, "GET /installation-stage/"+info.Trace, "", 200)
		var got installationTrace
		if phase == "online" {
			phase = "enroll"
		}
		if json.Unmarshal(data, &got) != nil || got.Stage != phase {
			t.Fatal(string(data))
		}
	}
	if status, err := s.onboarding("a", nil); err != nil || status.Online || status.Phase != "new" {
		t.Fatal(status.Phase, err)
	}
	if hint := s.installations.lookup(info.Trace, "enroll", time.Now().Add(time.Hour)); hint.Stage != "" {
		t.Fatal("trace not expired")
	}
}

func TestInstallationWaitForAuthenticatedExchange(t *testing.T) {
	s, _ := fixture(t)
	var attempts, exchanges atomic.Int32
	h := s.Handler()
	release := make(chan struct{})
	gateway := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/node/enroll":
			attempts.Add(1)
		case "/api/v2/node/exchange":
			exchanges.Add(1)
			if len(r.TLS.PeerCertificates) != 1 {
				t.Error("missing client identity")
			}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		h.ServeHTTP(w, r)
	}))
	gateway.TLS = testTLSConfig(t, s)
	gateway.StartTLS()
	defer gateway.Close()
	// Keep the Unix path below the macOS and Linux sun_path bounds.
	dir, err := os.MkdirTemp("", "ha-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "empty")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	req := node.LocalCheck{ID: "a", Fingerprint: s.Fingerprint(), Version: "dev"}
	options := node.Options{ID: req.ID, Version: req.Version, Fingerprint: req.Fingerprint, Controller: gateway.URL, LocalStatus: true, TokenFile: path, Driver: driver.Options{DataDir: dir}}
	go func() {
		done <- node.Run(ctx, options)
	}()
	want := func(phase string) {
		t.Helper()
		deadline := time.Now().Add(12 * time.Second)
		for {
			state, err := node.CheckLocal(dir, req)
			if state == phase && (err == nil) == (phase == "online") {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("wanted %s, got %s (%v)", phase, state, err)
			}
			time.Sleep(35 * time.Millisecond)
		}
	}
	want("pending")
	if attempts.Load() != 0 {
		t.Fatal("empty token sent")
	}
	retry := func(key string) {
		t.Helper()
		r := req
		r.Retry = key
		if v, err := node.CheckLocal(dir, r); err != nil || v != "pending" {
			t.Fatal(v, err)
		}
	}
	retry(identity.Random())
	want("rejected")
	d, err := s.onboarding("a", nil)
	if err != nil {
		t.Fatal(err)
	}
	d, err = s.onboarding("a", &onboardingReview{Review: d.Review, Action: "issue"})
	if err != nil {
		t.Fatal(err)
	}
	retry(d.Token)
	want("enrolled")
	if state, err := s.onboarding("a", nil); err != nil || state.Online || state.Phase != "registered" {
		t.Fatal(state.Phase, err)
	}
	close(release)
	want("online")
	if attempts.Load() != 2 || exchanges.Load() == 0 {
		t.Fatal("bad enrollment count")
	}
	for _, mutate := range []func(*node.LocalCheck){
		func(q *node.LocalCheck) { q.Retry = d.Token }, func(q *node.LocalCheck) { q.Version = "v2.1.0" },
		func(q *node.LocalCheck) { q.ID = "ix" }, func(q *node.LocalCheck) { q.Drivers = true },
		func(q *node.LocalCheck) { q.Since = time.Now().Unix() + 3600 }, func(q *node.LocalCheck) { q.Fingerprint = strings.Repeat("0", 64) },
	} {
		r := req
		mutate(&r)
		if _, err := node.CheckLocal(dir, r); err == nil {
			t.Fatal("incompatible status or credential accepted")
		}
	}
	if state, err := s.onboarding("a", nil); err != nil || !state.Online || state.Phase != "online" {
		t.Fatal(state.Phase, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range entries {
		if !f.Type().IsRegular() {
			continue
		}
		stream, err := os.Open(filepath.Join(dir, f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(stream)
		stream.Close()
		if err != nil || strings.Contains(string(b), d.Token) {
			t.Fatal("credential in Node storage")
		}
	}
}

func TestDiscoveryBindsKeyAndEnrolledIdentity(t *testing.T) {
	s, _ := fixture(t)
	g := testConsole(t, s)
	a, b := g.login(t), g.login(t)
	type key struct {
		Review    string
		Token     string
		Remaining int
		NodeKey   string `json:"node_key"`
	}
	empty := kernelAPI[key](t, a, "GET /discovery", nil, 200)
	if empty.Review == "" {
		t.Fatal("unbound empty state")
	}
	old := kernelAPI[key](t, b, "POST /discovery", map[string]any{"count": 2, "review": empty.Review}, 200)
	if old.Token == "" || old.Review == empty.Review {
		t.Fatal("unbound replacement")
	}
	for _, count := range []int{0, 3} {
		a.call(t, "POST /discovery", packageBody(t, map[string]any{"count": count, "review": empty.Review}), 409)
	}
	csr, _, err := identity.CSR("new-ix", "")
	if err != nil {
		t.Fatal(err)
	}
	cert, err := s.enroll(spec.Enrollment{ID: "new-ix", Address: "192.0.2.22", CSR: csr, Token: old.Token})
	if err != nil {
		t.Fatal(err)
	}
	current := kernelAPI[key](t, b, "GET /discovery?node=new-ix", nil, 200)
	leaf, err := parse(cert)
	if err != nil || current.NodeKey != identity.Fingerprint(leaf) || current.Review != old.Review || current.Remaining != 1 || current.Token != "" {
		t.Fatal("enrollment not bound to current discovery key")
	}
	other := kernelAPI[key](t, b, "GET /discovery?node=a", nil, 200)
	if other.NodeKey != "" {
		t.Fatal("unrelated identity attributed to discovery")
	}
	next := kernelAPI[key](t, a, "POST /discovery", map[string]any{"count": 3, "review": old.Review}, 200)
	b.call(t, "POST /discovery", packageBody(t, map[string]any{"count": 0, "review": old.Review}), 409)
	got := kernelAPI[key](t, a, "GET /discovery?node=new-ix", nil, 200)
	if got.NodeKey != "" || got.Remaining != 3 || got.Review != next.Review || got.Token != "" {
		t.Fatal("old window revoked the new discovery key")
	}
}
