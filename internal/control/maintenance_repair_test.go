package control

import (
	"encoding/json"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/sshinstall"
	"os/exec"
	"strings"
	"testing"
)

func TestMaintenanceRepairAndPreview(t *testing.T) {
	s, _ := fixture(t)
	peer := join(t, s, "a")
	site := testConsole(t, s)
	admin := site.login(t)
	for _, tc := range []struct {
		drivers []string
		state   string
		script  bool
	}{
		{nil, "legacy", true}, {[]string{"upgrade-check-noexec"}, "noexec", true}, {[]string{"upgrade-check-ok"}, "ok", false},
		{[]string{"upgrade-check-noexec", "upgrade-container"}, "noexec", false}, {[]string{"docker-updates-v1"}, "image", false},
	} {
		r := spec.Report{Status: spec.NodeStatus{ID: "a", Version: "v2.9.1", Drivers: append([]string{"native", "maint-v1", "updates-v1"}, tc.drivers...)}}
		if _, e := s.exchange(peer, r); e != nil {
			t.Fatal(e)
		}
		raw, _ := admin.call(t, "GET /maintenance/preflight/a", "", 200)
		var v repairView
		if e := json.Unmarshal(raw, &v); e != nil || v.Review == "" || v.State != tc.state || (v.Command != "") != tc.script {
			t.Fatal(e, v.State, tc.state)
		}
		if v.Command != "" {
			if strings.Contains(v.Command, "@NODE@") || !strings.Contains(v.Command, "ExecPaths=") || !strings.Contains(v.Command, s.fingerprint) {
				t.Fatal("missing scope")
			}
			c := exec.Command("sh", "-n")
			c.Stdin = strings.NewReader(v.Command)
			if e := c.Run(); e != nil {
				t.Fatal(e)
			}
		}
		lifecyclePost(t, admin, "/maintenance/preflight/a", map[string]any{"review": v.Review, "target": "unapproved"}, 409)
	}
	for _, probe := range []string{"a'\ncmd", "/tmp", "$(id)"} {
		if _, e := sshinstall.RepairScript(probe, s.fingerprint, "v2.10.0"); e == nil {
			t.Fatalf("accepted invalid host ID")
		}
	}
}
