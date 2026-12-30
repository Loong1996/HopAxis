package control

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPublicMonitoringBounds(t *testing.T) {
	s, c := fixture(t)
	peer := join(t, s, "a")
	now := time.Now().UTC()
	reading := 14.7
	st := spec.NodeStatus{ID: "a", Error: "fake-cookie", Resources: &spec.Resources{SampledAt: now, CPU: &reading, Memory: &reading, Public: []string{"192.0.2.1"}}}
	if _, e := s.exchange(peer, spec.Report{Status: st}); e != nil {
		t.Fatal(e)
	}
	guest := testConsole(t, s)
	admin := guest.login(t)
	guest.call(t, "GET /public-metrics", "", 401)
	const body = `{"enabled":true,"revision":1,"version":0,"confirm":true,"path":"my-site","members":[{"node":"a","alias":"展示一","hours":1,"fields":["cpu"]}]}`
	for _, bad := range []string{strings.Replace(body, "展示一", "a", 1), strings.Replace(body, "展示一", "192.0.2.1", 1), strings.Replace(body, "cpu", "identity", 1), strings.Replace(body, "my-site", "../admin", 1)} {
		admin.call(t, "POST /public-metrics", bad, 422)
	}
	admin.call(t, "POST /public-metrics", body, 200)
	raw, _ := guest.call(t, "GET /public/monitor/my-site", "", 200)
	for _, x := range []string{"cookie", "192.0.2.1", "10.1.0.1", "memory", "error", "node_id", "last_seen"} {
		if strings.Contains(string(raw), x) {
			t.Fatal("leak", x)
		}
	}
	var result publicMetrics
	if e := json.Unmarshal(raw, &result); e != nil || len(result.Hosts) != 1 || result.Hosts[0].Points[0].Values["cpu"] != reading {
		t.Fatal("sample", string(raw))
	}
	if _, e := s.registration("a", true); e != nil {
		t.Fatal(e)
	}
	guest.call(t, "GET /public/monitor/my-site", "", 404)
	join(t, s, "a")
	if _, e := s.recordBoard(now.Add(time.Minute)); e != nil {
		t.Fatal(e)
	}
	guest.call(t, "GET /public/monitor/my-site", "", 404)
	if j := submit(t, s, spec.Catalog{Nodes: c.Nodes[1:]}, 1); j.Status != "succeeded" {
		t.Fatal(j)
	}
	host := publicMetricHost{Alias: "zone", Hours: 1, Step: 60}
	m := metricsMember{Node: "a", Fields: []string{"latency", "success", "failure"}}
	st.Enrolled, st.Online = true, true
	events := []nodeProbeEvent{{Node: "a", At: now.Unix(), State: "ok", LatencyMS: 18}, {Node: "a", At: now.Unix(), State: "failed"}, {Node: "a", At: now.Add(-2 * time.Minute).Unix(), State: "ok", LatencyMS: 390}}
	p := publicSample(m, st, nil, events, now)
	if p.Values["latency"] != 18 || p.Values["success"] != 50 || p.Values["failure"] != 50 {
		t.Fatal("incorrect series")
	}
	appendMetric(&host, p)
	st.Online = false
	appendMetric(&host, publicSample(m, st, nil, nil, now.Add(time.Minute)))
	if len(host.Points[1].Values) != 0 {
		t.Fatal("offline fabricated")
	}
	appendMetric(&host, publicSample(m, st, nil, nil, now.Add(63*time.Minute)))
	if len(host.Points) != 1 {
		t.Fatal("out of window")
	}
}
