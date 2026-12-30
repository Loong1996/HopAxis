package control

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// These are in-memory diagnostic samples, never dial targets. The ordinary
// Linux forwarding path is covered separately by geography.py.
func TestSourceGeoOfflineBrowser(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_GEO_UI") != "chromium" {
		t.Skip("requires opt-in Chromium with Python Playwright")
	}
	s, c := fixture(t)
	peer := join(t, s, "a")
	c.Templates = []spec.Template{{ID: "t", Driver: "native", Allow: []string{"127.0.0.1"}, Protocol: "tcp", Paths: []spec.Path{{Entry: "a"}}}}
	c.Services = []spec.Service{{ID: "s", Name: "示例入口", TemplateID: "t", Port: 20001, Target: "127.0.0.1:21413"}}
	submit(t, s, c, 1)
	report := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{"native", spec.SourceFeature}}}
	run := func() spec.Reply {
		t.Helper()
		reply, e := s.exchange(peer, report)
		if e != nil {
			t.Fatal(e)
		}
		return reply
	}
	a := run().Target
	if a == nil || len(a.Listeners) != 1 {
		t.Fatal("missing entry")
	}
	report.Applied, report.Operation = a.Generation, a.Operation
	if run().Sources != nil {
		t.Fatal("unexpected authorization")
	}
	admin := testConsole(t, s).login(t)
	admin.call(t, "POST /sources", `{"action":"enable","confirm":true,"hours":24,"regions":[{"cidr":"10.0.0.0/8","name":"内部演练"}]}`, 200)
	policy := run().Sources
	if policy == nil {
		t.Fatal("missing source grant")
	}
	report.Sources = &spec.SourceReport{Ticket: policy.Ticket}
	for _, v := range []struct {
		addr    string
		traffic uint64
	}{
		{"223.5.5.5", 56}, {"2400:3200::1", 47}, {"240c::6666", 44}, {"114.114.114.114", 27}, {"8.8.8.8", 17}, {"2001:4860:4860::8888", 8},
		{"1.1.1.1", 7}, {"127.0.0.1", 4}, {"192.0.2.1", 3}, {"10.0.0.1", 2},
	} {
		report.Sources.Rows = append(report.Sources.Rows, spec.SourceRow{Listener: a.Listeners[0].ID, IP: v.addr, RX: v.traffic << 20, TX: v.traffic << 18})
	}
	run()
	ctx, stop := context.WithTimeout(t.Context(), 65*time.Second)
	defer stop()
	cmd := exec.CommandContext(ctx, "python3", "-B", "../../scripts/bench_management/geo_preview.py")
	body, _ := json.Marshal([]string{strings.TrimSuffix(admin.base, "/api/v2"), s.fingerprint, admin.cookie.Name, admin.cookie.Value})
	cmd.Stdin = bytes.NewReader(body)
	if out, e := cmd.CombinedOutput(); e != nil {
		// Never let a fixture exception disclose the application cookie.
		t.Fatalf("isolated geography browser: %v: %.1500s", e, bytes.ReplaceAll(out, []byte(admin.cookie.Value), []byte("[redacted]")))
	}
	admin.call(t, "POST /sources", `{"action":"stop"}`, 200)
}
