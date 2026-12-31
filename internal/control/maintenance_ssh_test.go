package control

import (
	"encoding/json"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestDeliverySSHTicket(t *testing.T) {
	s, _ := fixture(t)
	peer := join(t, s, "a")
	site := testConsole(t, s)
	admin := site.login(t)
	r := spec.Report{Status: spec.NodeStatus{ID: "a", Version: "v2.8.0", Drivers: []string{"maint-v1", "updates-v1", "native"}}}
	if _, err := s.exchange(peer, r); err != nil {
		t.Fatal(err)
	}
	issue := func(origin string, code int) string {
		data, _ := admin.call(t, "POST /maintenance/ssh", packageBody(t, map[string]any{"node": "a", "current": "v2.8.0", "version": "v2.9.0", "origin": origin, "confirm": true, "accelerate": true}), code)
		if code != 200 {
			return ""
		}
		var v struct {
			Command string `json:"command"`
		}
		if err := json.Unmarshal(data, &v); err != nil {
			t.Fatal(err)
		}
		return v.Command
	}
	issue("https://invalid.example/'set", 422)
	issue("http://bad.example", 422)
	issue("https://user@panel.example", 422)
	first := issue("https://panel.example", 200)
	cmd := issue("https://panel.example", 200)
	ticket := func(command string) string {
		for _, line := range strings.Split(command, "\n") {
			if strings.HasPrefix(line, `{"ticket":`) {
				return line
			}
		}
		t.Fatal("missing ticket")
		return ""
	}
	consume := func(raw string, want int) {
		req := httptest.NewRequest("POST", "https://panel.example/api/v2/node/maintenance-trigger", strings.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatal("activation", rec.Code, want, rec.Body.String())
		}
	}
	consume(ticket(first), 404)
	consume(strings.TrimSuffix(ticket(cmd), "}")+`,"target":"v2.9.3"}`, 404)
	// Execute only with disposable status and transfer stand-ins.
	if _, err := exec.LookPath("bash"); err == nil {
		for _, mode := range []string{"native", "docker"} {
			dir := t.TempDir()
			for name, data := range map[string]string{
				"hopaxis": `if [ -f "$TEST_HOME/ok" ]; then case "$*" in *v2.9.0) echo online;; esac; else case "$*" in *v2.8.0) echo online;; esac; fi`,
				"docker":  `case "$1" in ps) printf '%064d\n' 9;; exec) shift 3; exec "$TEST_HOME/hopaxis" "$@";; esac`,
				"curl":    `cat >"$TEST_HOME/ok"; printf 204`,
				"sleep":   "exit 0",
			} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+data+"\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			repl := strings.NewReplacer("export PATH=", "export PATH="+dir+":", "/usr/local/bin/hopaxis", dir+"/hopaxis", "/var/lib/hopaxis/node", dir+"/node")
			if mode == "native" {
				if err := os.Mkdir(dir+"/node", 0700); err != nil {
					t.Fatal(err)
				}
			}
			c := exec.Command("bash")
			c.Stdin = strings.NewReader(repl.Replace(cmd))
			c.Env = []string{"TEST_HOME=" + dir}
			if b, e := c.CombinedOutput(); e != nil || !strings.Contains(string(b), "升级完成") {
				t.Fatal(mode, e, string(b))
			}
			if b, e := os.ReadFile(dir + "/ok"); e != nil || strings.TrimSpace(string(b)) != ticket(cmd) {
				t.Fatal("instruction failed")
			}
		}
	}
	consume(ticket(cmd), 204)
	consume(ticket(cmd), 404)
	rep, err := s.exchange(peer, r)
	if err != nil || rep.Maintenance == nil || rep.Maintenance.Version != "v2.9.0" || rep.Maintenance.Accelerate || time.Now().After(rep.Maintenance.Expires) {
		t.Fatal("wrong maintenance", rep, err)
	}

}

func TestDeliverySSHExpiry(t *testing.T) {
	s, _ := fixture(t)
	s.mu.Lock()
	s.sshUpgrade = map[string]upgradeTicket{identity.Hash("invalid-already-expired-01234"): {until: time.Now().Add(-time.Second), session: "valid"}}
	s.sessions["valid"] = time.Now().Add(time.Hour)
	s.mu.Unlock()
	req := httptest.NewRequest(http.MethodPost, "https://panel.example/api/v2/node/maintenance-trigger", strings.NewReader(`{"ticket":"invalid-already-expired-01234"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != 404 {
		t.Fatal(rec.Code)
	}
}
