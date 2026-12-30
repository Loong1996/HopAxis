package cli

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/control"
	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/node"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestHandoffPairRealReceiver(t *testing.T) {
	const version = "v2.4.0"
	const pwd = "handoff-temporary-2026"
	dir := t.TempDir()
	oldDir, dest := filepath.Join(dir, "old"), filepath.Join(dir, "next")
	target := httptest.NewUnstartedServer(nil)
	defer target.Close()
	address := "https://" + target.Listener.Addr().String()
	t.Setenv("HOPAXIS_MANAGEMENT_ORIGINS", address)
	t.Setenv("HOPAXIS_DB_DRIVER", "")
	t.Setenv("HOPAXIS_DB_DSN_FILE", "")
	s, e := control.Open(control.Options{Version: version, DataDir: oldDir, Password: pwd})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	handler := s.Handler()
	approvals := make(chan string, 1)
	origin := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/handoff/claim" {
			raw, _ := io.ReadAll(r.Body)
			r.Body.Close()
			var c control.MigrationClaim
			if json.Unmarshal(raw, &c) == nil && c.Version == version {
				select {
				case approvals <- identity.Hash(c.Receiver)[:16]:
				default:
				}
			}
			r.Body = io.NopCloser(bytes.NewReader(raw))
		}
		handler.ServeHTTP(w, r)
	}))
	serve := func(server *httptest.Server, c *control.Server) {
		server.TLS = c.TLSConfig()
		cert, e := server.TLS.GetCertificate(nil)
		if e != nil {
			t.Fatal(e)
		}
		server.TLS.Certificates = []tls.Certificate{*cert}
		server.StartTLS()
	}
	serve(origin, s)
	defer origin.Close()
	pin := s.Fingerprint()
	client, e := handoffClient(pin)
	if e != nil {
		t.Fatal(e)
	}
	defer client.CloseIdleConnections()
	call := func(host, path string, body map[string]any, code int) []byte {
		t.Helper()
		var resp *http.Response
		var err error
		if body == nil {
			resp, err = client.Get(host + "/api/v2/" + path)
		} else {
			data, _ := json.Marshal(body)
			resp, err = client.Post(host+"/api/v2/"+path, "application/json", bytes.NewReader(data))
		}
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != code {
			t.Fatalf("unexpected %s status %d, err %v", path, resp.StatusCode, err)
		}
		return b
	}
	login := map[string]any{"password": pwd}
	call(origin.URL, "login", login, 200)
	t.Setenv("HOPAXIS_WG_FILE", "")
	var plan spec.Preview
	catalog := spec.Catalog{Nodes: []spec.Node{{ID: "edge", Address: "127.0.0.1", Bind: "127.0.0.1"}}}
	if e = json.Unmarshal(call(origin.URL, "plans", map[string]any{"revision": 0, "catalog": catalog}, 200), &plan); e != nil || plan.ID == "" {
		t.Fatal(e)
	}
	call(origin.URL, "plans/"+plan.ID+"/apply", map[string]any{}, 200)
	var enroll struct{ Token string }
	if e = json.Unmarshal(call(origin.URL, "nodes/edge/enroll", map[string]any{}, 200), &enroll); e != nil {
		t.Fatal(e)
	}
	tokenPath := filepath.Join(dir, "token")
	if e = os.WriteFile(tokenPath, []byte(enroll.Token), 0600); e != nil {
		t.Fatal(e)
	}
	worker, stop := context.WithCancel(t.Context())
	nodeDone := make(chan error, 1)
	go func() {
		nodeDone <- node.Run(worker, node.Options{ID: "edge", Controller: origin.URL, Fingerprint: pin, TokenFile: tokenPath, Version: version, Driver: driver.Options{DataDir: filepath.Join(dir, "node")}})
	}()
	stopNode := sync.OnceFunc(func() {
		stop()
		if e := <-nodeDone; e != nil {
			t.Error(e)
		}
	})
	defer stopNode()
	for end := time.Now().Add(15 * time.Second); ; {
		if bytes.Contains(call(origin.URL, "onboarding/edge", nil, 200), []byte(spec.LifecycleFeature)) {
			break
		}
		if time.Now().After(end) {
			t.Fatal("node did not join")
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Hold a real TCP flow through the independent Node throughout the
	// source fence, target startup, old-address relay and direct reconnect.
	echo, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer echo.Close()
	go func() {
		conn, err := echo.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.Copy(conn, conn)
	}()
	reservation, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	local := reservation.Addr().(*net.TCPAddr)
	reservation.Close()
	catalog.Templates = []spec.Template{{ID: "native", Driver: "native", Protocol: "tcp", Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "edge"}}}}
	catalog.Services = []spec.Service{{ID: "echo", TemplateID: "native", Port: local.Port, Target: echo.Addr().String()}}
	if e = json.Unmarshal(call(origin.URL, "plans", map[string]any{"revision": 1, "catalog": catalog}, 200), &plan); e != nil {
		t.Fatal(e)
	}
	call(origin.URL, "plans/"+plan.ID+"/apply", map[string]any{}, 200)
	for end := time.Now().Add(12 * time.Second); ; {
		var job spec.Job
		if e = json.Unmarshal(call(origin.URL, "jobs/"+plan.ID, nil, 200), &job); e != nil {
			t.Fatal(e)
		}
		if job.Status == "succeeded" {
			break
		}
		if job.Status == "failed" || time.Now().After(end) {
			t.Fatal(job)
		}
		time.Sleep(100 * time.Millisecond)
	}
	stream, e := net.DialTimeout("tcp4", local.String(), 2*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer stream.Close()
	checkFlow := func() {
		t.Helper()
		_ = stream.SetDeadline(time.Now().Add(3 * time.Second))
		nonce := identity.Random()
		if _, e := io.WriteString(stream, nonce); e != nil {
			t.Fatal(e)
		}
		buf := make([]byte, len(nonce))
		if _, e := io.ReadFull(stream, buf); e != nil || string(buf) != nonce {
			t.Fatal("interrupted flow", e)
		}
	}
	checkFlow()
	issue := map[string]any{"password": pwd, "confirm": true, "revision": 2, "action": "issue", "address": address}
	decodeOffer := func() (o struct {
		Code  string
		Offer control.MigrationStatus
	}) {
		if e := json.Unmarshal(call(origin.URL, "handoff/pair", issue, 200), &o); e != nil || o.Code == "" {
			t.Fatal("issue failed", e)
		}
		return
	}
	first := decodeOffer()
	reject := map[string]any{"password": pwd, "confirm": true, "action": "reject", "id": first.Offer.ID}
	call(origin.URL, "handoff/pair", reject, 200)
	issue["id"] = first.Offer.ID
	second := decodeOffer()
	if second.Code == first.Code {
		t.Fatal("code was reused")
	}
	codeFile, secret := filepath.Join(dir, "code"), filepath.Join(dir, "pass")
	for path, value := range map[string]string{codeFile: second.Code, secret: identity.Random()} {
		if e = os.WriteFile(path, []byte(value), 0600); e != nil {
			t.Fatal(e)
		}
	}
	args := []string{"receive", "--data", dest, "--revision", "2", "--retire-source", "--controller", origin.URL, "--fingerprint", pin, "--target-origin", address, "--migration-code-file", codeFile, "--passphrase-file", secret}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	invoke := func(build string) error {
		return Run(ctx, build, append([]string{"handoff"}, args...))
	}
	if e = invoke("v2.3.0"); e == nil {
		t.Fatal("different version accepted")
	}
	done := make(chan error, 1)
	go func() { done <- invoke(version) }()
	var challenge string
	select {
	case challenge = <-approvals:
	case e = <-done:
		t.Fatalf("unexpected receiver exit: %v", e)
	case <-ctx.Done():
		t.Fatal("no claim")
	}
	for {
		b := call(origin.URL, "handoff/pair", nil, 200)
		if bytes.Contains(b, []byte(second.Code)) || bytes.Contains(b, []byte(challenge)) {
			t.Fatal("code disclosed by status")
		}
		if bytes.Contains(b, []byte("requested")) {
			break
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(50 * time.Millisecond)
	}
	approve := map[string]any{"action": "approve", "id": second.Offer.ID, "confirm": true, "password": pwd, "nodes": []string{"edge"}, "challenge": "wrong"}
	call(origin.URL, "handoff/pair", approve, 409)
	approve["challenge"] = challenge
	call(origin.URL, "handoff/pair", approve, 200)
	if e = <-done; e != nil {
		t.Fatal(e)
	}
	if _, e = control.RetiredSource(oldDir); e != nil {
		t.Fatal(e)
	}
	call(origin.URL, "handoff", nil, 503)
	checkFlow()
	restored, e := control.Open(control.Options{Version: version, Advertise: address, DataDir: dest})
	if e != nil {
		t.Fatal(e)
	}
	defer restored.Close()
	if restored.Fingerprint() != pin {
		t.Fatal("identity changed")
	}
	targetHandler := restored.Handler()
	var direct atomic.Int32
	target.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == target.Listener.Addr().String() && (r.URL.Path == "/api/v2/node/exchange" || r.URL.Path == "/api/v2/node/pulse") {
			direct.Add(1)
		}
		targetHandler.ServeHTTP(w, r)
	})
	serve(target, restored)
	origin.Close()
	relay, stopRelay := context.WithCancel(t.Context())
	relayDone := make(chan error, 1)
	go func() {
		relayDone <- relayHandoff(relay, oldDir, strings.TrimPrefix(origin.URL, "https://"), target.Listener.Addr().String())
	}()
	defer func() {
		stopRelay()
		if e := <-relayDone; e != nil {
			t.Error(e)
		}
	}()
	defer stopNode()
	call(address, "login", login, 200)
	for {
		b := call(address, "handoff/pair", nil, 200)
		if bytes.Contains(b, []byte(`"phase":"active"`)) && bytes.Contains(b, []byte("已回连并确认规则")) && direct.Load() > 0 {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("takeover failed", string(b), direct.Load())
		}
		time.Sleep(50 * time.Millisecond)
	}
	checkFlow()
	if _, e = os.Stat(filepath.Join(dest, control.HandoffProof)); !os.IsNotExist(e) {
		t.Fatal("receiver proof not consumed")
	}
}
