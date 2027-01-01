package cli

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/control"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
	"github.com/Loong1996/HopAxis/v2/scripts"
)

func hostFixture(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestHostCommandsGuard(t *testing.T) {
	if len(scripts.LinuxManager) >= 120<<10 || !strings.Contains(scripts.LinuxManager, "def lifecycle(") {
		t.Fatal("embedded host helper missing or too large for Linux argv")
	}
	for _, cmd := range []string{"update", "uninstall"} {
		if err := Run(t.Context(), "dev", []string{cmd, "--help"}); !errors.Is(err, flag.ErrHelp) {
			t.Fatal(err)
		}
	}
	for _, args := range []string{"update all", "update node --docker --native", "update node --version dev", "update /tmp", "uninstall --yes --purge", "uninstall all --dir /home/../", "uninstall node --role all --purge --yes", "uninstall node --docker --native", "uninstall other"} {
		if err := Run(t.Context(), "dev", append(strings.Fields(args), "--check")); err == nil {
			t.Fatal(args)
		}
	}
	root := t.TempDir()
	base := filepath.Join(root, "etc")
	hostFixture(t, filepath.Join(base, "node.env"), "HOPAXIS_CONTROLLER=https://example.test\nHOPAXIS_FINGERPRINT="+strings.Repeat("a", 64)+"\nHOPAXIS_NODE_ID=here\nHOPAXIS_PASSWORD_FILE=/unrelated\n")
	h := hostUpgrade{hostCommand: hostCommand{dir: root}}
	if err := h.resolve(base, root); err != nil || h.role != "node" || h.id != "here" || h.address != "https://example.test" || h.password != "" {
		t.Fatal(err)
	}
	hostFixture(t, filepath.Join(root, "controller-ca.pem"), "test")
	hostFixture(t, filepath.Join(root, ".install"), "id v2.4.0 full 0.0.0.0 9922 - pin 1 image sums")
	h = hostUpgrade{hostCommand: hostCommand{dir: root}}
	if err := h.resolve(base, root); err == nil {
		t.Fatal("must select role")
	}
	h.role = "controller"
	if err := h.resolve(base, root); err != nil || h.address != "https://127.0.0.1:9922" || !h.docker {
		t.Fatal(err)
	}
	for _, mode := range []string{"0", "1"} {
		hostFixture(t, filepath.Join(base, ".node-install", "request"), "docker\n"+mode+"\nv2.9.0\namd64\nmachine\nhttps://[::1]:9800\n"+strings.Repeat("b", 64)+"\n\n\n\n\n")
		h = hostUpgrade{hostCommand: hostCommand{role: "node", dir: root, docker: true}}
		if err := h.resolve(base, root); err != nil || h.address != "https://[::1]:9800" || h.id != "machine" {
			t.Fatal(err)
		}
	}
	for _, address := range []string{"http://example.com", "https://user@example.com", "https://example.com/path", "https://example.com?a=b"} {
		h.address = address
		if _, err := h.client(); err == nil {
			t.Fatal("accepted untrusted origin")
		}
	}
}

func TestHostUpdateController(t *testing.T) {
	t.Setenv("HOPAXIS_DB_DRIVER", "")
	t.Setenv("HOPAXIS_DB_DSN_FILE", "")
	t.Setenv("HOPAXIS_MIRROR_ONLY", "1")
	root := t.TempDir()
	bridge := updatecenter.NativeBridge(root)
	status := updatecenter.Status{Mode: updatecenter.Native, Role: updatecenter.Controller, Generation: "host-update", Version: "v2.8.0", Phase: updatecenter.Idle, Updated: time.Now()}
	raw, _ := json.Marshal(status)
	file := hostFixture(t, filepath.Join(bridge, "status.json"), string(raw))
	const secret = "local-test-password-1"
	packages := filepath.Join(root, "versions")
	hostFixture(t, filepath.Join(packages, "v2.9.1", "SHA256SUMS"), "offline-selection-only")
	controller, err := control.Open(control.Options{DataDir: root, Password: secret, Version: status.Version, UpdateBridge: bridge, UpdateDir: packages})
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Close()
	app := controller.Handler()
	var applied atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/updates/apply" {
			app.ServeHTTP(w, r)
			return
		}
		reply := httptest.NewRecorder()
		app.ServeHTTP(reply, r)
		if reply.Code == 200 {
			data, err := os.ReadFile(filepath.Join(bridge, "request.json"))
			var req updatecenter.Request
			if err != nil || json.Unmarshal(data, &req) != nil || req.Target != "v2.9.1" || req.Action != "upgrade" || req.From != status.Version {
				t.Error("unexpected update request", err)
			}
			// The isolated mailbox substitutes for a real process restart.
			result := status
			result.Version = req.Target
			result.History = []updatecenter.Record{{ID: req.ID, Target: req.Target, Status: "succeeded"}}
			raw, _ := json.Marshal(result)
			if err := os.WriteFile(file, raw, 0600); err != nil {
				t.Error(err)
			}
			applied.Add(1)
		}
		w.WriteHeader(reply.Code)
		_, _ = w.Write(reply.Body.Bytes())
	}))
	srv.TLS = controller.TLSConfig()
	cert, err := srv.TLS.GetCertificate(nil)
	if err != nil {
		t.Fatal(err)
	}
	srv.TLS.Certificates = []tls.Certificate{*cert}
	srv.StartTLS()
	defer srv.Close()
	h := hostUpgrade{hostCommand: hostCommand{role: "controller", native: true, dir: root, yes: true, check: true},
		password: hostFixture(t, filepath.Join(root, "test-pass"), secret), timeout: 5 * time.Second, address: srv.URL}
	if err = h.resolve(root, root); err != nil {
		t.Fatal(err)
	}
	c, err := h.client()
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseIdleConnections()
	if err = h.update(t.Context(), c); err != nil || applied.Load() != 0 {
		t.Fatal(err)
	}
	h.check = false
	h.version = "" // simulate a second invocation immediately after --check
	if err = h.update(t.Context(), c); err != nil || applied.Load() != 1 {
		t.Fatal(err)
	}
}

func TestHostUpdateNode(t *testing.T) {
	root := t.TempDir()
	pass := hostFixture(t, filepath.Join(root, "password"), "test-credential")
	var queued atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/login":
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["password"] != "test-credential" {
				t.Error("credentials not sent in POST body")
			}
			http.SetCookie(w, &http.Cookie{Name: "auth", Value: "valid", Path: "/", Secure: true})
			fmt.Fprint(w, "{}")
		case "/api/v2/logout":
			fmt.Fprint(w, "{}")
		case "/api/v2/state":
			if _, err := r.Cookie("auth"); err != nil {
				t.Error("missing cookie")
			}
			fmt.Fprint(w, `{"version":"v2.10.0","nodes":[{"id":"a","online":true,"version":"v2.8.0","drivers":["updates-v1","maint-v1"]}]}`)
		case "/api/v2/maintenance":
			if r.Method == "POST" {
				var req struct {
					Action, Version string
					Nodes           []string
					Expected        map[string]struct{ Current string }
				}
				if json.NewDecoder(r.Body).Decode(&req) != nil || req.Version != "v2.10.0" || req.Action != "upgrade" || len(req.Nodes) != 1 || req.Nodes[0] != "a" || req.Expected["a"].Current != "v2.8.0" || queued.Swap(true) {
					t.Error("unexpected job")
				}
				fmt.Fprint(w, "{}")
				return
			}
			if queued.Load() {
				fmt.Fprint(w, `[{"id":"new","action":"upgrade","node":"a","version":"v2.10.0","status":"succeeded","result":"v2.10.0"}]`)
			} else {
				fmt.Fprint(w, `[{"id":"old","action":"upgrade","node":"a","version":"v2.10.0","status":"failed"}]`)
			}
		default:
			t.Error("unexpected endpoint", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	h := hostUpgrade{hostCommand: hostCommand{role: "node", yes: true, check: true}, id: "a", password: pass, address: srv.URL, pin: identity.Fingerprint(srv.Certificate()), timeout: 3 * time.Second}
	c, err := h.client()
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseIdleConnections()
	if err = h.update(context.Background(), c); err != nil || queued.Load() {
		t.Fatal(err)
	}
	h.check = false
	if err = h.update(t.Context(), c); err != nil || !queued.Load() {
		t.Fatal(err)
	}
}
