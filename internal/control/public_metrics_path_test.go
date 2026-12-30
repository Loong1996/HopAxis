package control

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPublicMetricCustomRoute(t *testing.T) {
	s, _ := fixture(t)
	peer := join(t, s, "a")
	cpu, mem := 16., 77.125
	_, e := s.exchange(peer, spec.Report{Status: spec.NodeStatus{ID: "a", Error: "fake-secret", Resources: &spec.Resources{SampledAt: time.Now(), CPU: &cpu, Memory: &mem}}})
	settlementCheck(t, e)
	guest := testConsole(t, s)
	admin := guest.login(t)
	cfg := metricsInput{metricsConfig: metricsConfig{Enabled: true, Members: []metricsMember{{Node: "a", Alias: "北区", Hours: 720, Fields: []string{"cpu"}}}}, Revision: 1, Confirm: true}
	for _, bad := range []string{"/api/v2", "/admin", "/pages/public/test", "/components/frame", "/node-packages/one/two/three", "/releases/ver/file", "/assets/app", "/portal", "/monitor/foo", "/foo//bar", "/foo/../bar", "/foo/%61", "//other-site", "/foo?bar", "/foo/bar/b/c/d", "http://host.test", "/foo/"} {
		cfg.Path = bad
		inventoryPost(t, admin, "/public-metrics", cfg, 422)
	}
	cfg.Path = "/north/site-1"
	inventoryPost(t, admin, "/public-metrics", cfg, 200)
	shell := func(path string, code int) {
		t.Helper()
		resp, e := guest.http.Get(strings.TrimSuffix(guest.base, "/api/v2") + path)
		settlementCheck(t, e)
		defer resp.Body.Close()
		data, e := io.ReadAll(resp.Body)
		settlementCheck(t, e)
		if resp.StatusCode != code || code == 200 && (!strings.Contains(string(data), "metrics-public.js") || !strings.Contains(resp.Header.Get("Cache-Control"), "no-store")) {
			t.Fatal(path, resp.StatusCode)
		}
	}
	shell(cfg.Path, 200)
	shell("/north/site-2", 404)
	shell("/north/site-1?x", 404)
	shell("/%6eorth/site-1", 404)
	data, _ := guest.call(t, "GET /public/metrics"+cfg.Path, "", 200)
	for _, secret := range []string{"memory", "77.125", "fake-secret", "10.1.0.1", "node_id", "hostname", "cookie"} {
		if strings.Contains(string(data), secret) {
			t.Fatal("unexpected public field", secret)
		}
	}
	if !strings.Contains(string(data), `"cpu":16`) {
		t.Fatal("missing authorized point")
	}
	guest.call(t, "GET /public/monitor/site-1", "", 404)
	cfg.Version++
	cfg.Path = "other-page"
	cfg.Members[0].Fields = []string{"disk"}
	inventoryPost(t, admin, "/public-metrics", cfg, 200)
	shell("/north/site-1", 404)
	guest.call(t, "GET /public/metrics/north/site-1", "", 404)
	data, _ = guest.call(t, "GET /public/monitor/other-page", "", 200)
	if strings.Contains(string(data), "cpu") {
		t.Fatal("field survived revocation")
	}
	admin.call(t, "POST /public-metrics", `{"confirm":true,"enabled":false}`, 200)
	shell("/monitor/other-page", 404)
}
