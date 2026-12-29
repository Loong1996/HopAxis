package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/notify"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestNoticeRulesSparseSamples(t *testing.T) {
	for _, metric := range []string{"cpu", "memory", "disk"} {
		t.Run(metric, func(t *testing.T) {
			base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			r := noticeRule{ID: "r1", noticeRuleInput: noticeRuleInput{
				Metric: metric, Threshold: 90, Duration: 60, Recovery: 60,
			}}
			var tracker noticeTracker
			var watch noticeWatch
			check := func(when, sampled int, value float64, want string) {
				t.Helper()
				now := base.Add(time.Duration(when) * time.Second)
				n := spec.NodeStatus{ID: "a", Online: true, Enrolled: true, Resources: &spec.Resources{
					SampledAt: base.Add(time.Duration(sampled) * time.Second), CPU: &value, Memory: &value, Disk: &value,
				}}
				var ended bool
				watch, ended = tracker.observe(watch, r, n, now)
				tracker.CheckedAt = now
				got := "pending"
				switch {
				case ended:
					got = "recovered"
				case watch.Since.IsZero():
					got = "none"
				case !watch.NormalSince.IsZero():
					got = "recovering"
				case watch.Event != nil:
					got = "open"
				}
				if got != want {
					t.Fatalf("at %ds sample %ds: got %s, want %s", when, sampled, got, want)
				}
			}
			check(0, 0, 91, "pending")
			check(30, 0, 91, "pending")
			check(60, 0, 91, "pending")  // Re-reading one point cannot prove duration.
			check(90, 15, 93, "pending") // Delayed sample spans only 15 seconds.
			check(120, 90, 95, "open")
			check(150, 120, 40, "recovering")
			check(180, 120, 40, "recovering")
			check(210, 120, 40, "recovering")
			check(240, 145, 30, "recovering")
			check(270, 130, 30, "open") // Out-of-order data interrupts recovery.
			check(300, 300, 5, "recovering")
			check(330, 300, 5, "recovering")
			check(360, 360, 20, "recovered")
			if tracker.Sequence != 1 || watch.Event.Value != 95 || !watch.Event.FiredAt.Equal(base.Add(120*time.Second)) {
				t.Fatal(tracker.Sequence, watch.Event)
			}
			watch = noticeWatch{}
			check(390, 390, 91, "pending")
			check(480, 390, 91, "pending")
			check(570, 390, 91, "none") // At exactly three minutes the cached sample expires.
			check(600, 600, 91, "pending")
			check(690, 690, 91, "open") // A gap of exactly 90 seconds is still allowed.
			check(720, 720, 30, "recovering")
			check(811, 811, 30, "recovering") // A longer gap restarts the recovery timer.
			check(800, 800, 30, "recovering") // So does a controller clock rollback.
			check(859, 859, 30, "recovering")
			check(860, 860, 30, "recovered")
			if tracker.Sequence != 2 || !watch.NormalSince.Equal(base.Add(800*time.Second)) {
				t.Fatal(tracker.Sequence, watch.NormalSince)
			}
		})
	}
}

func TestNoticeRulesOfflineWithoutNewSamples(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	last := at.Add(-time.Minute)
	n := spec.NodeStatus{ID: "a", Enrolled: true, LastSeen: &last}
	r := noticeRule{ID: "r1", noticeRuleInput: noticeRuleInput{Metric: "offline", Duration: 60, Recovery: 30}}
	var tracker noticeTracker
	var w noticeWatch
	for i := range 5 {
		now := at.Add(time.Duration(i) * 30 * time.Second)
		if i >= 3 {
			n.Online, n.LastSeen = true, &now
		}
		var recovered bool
		w, recovered = tracker.observe(w, r, n, now)
		if (w.Event != nil) != (i >= 2) || recovered != (i == 4) {
			t.Fatal(i, w, recovered)
		}
		tracker.CheckedAt = now
	}
}

// A callback is invoked concurrently by each enabled channel. Keep a per-tick
// snapshot independent of provider order, with no address or real credentials.
func mockNoticeTick(t *testing.T, s *Server, c noticeSettings, now time.Time, st spec.State, fail string) map[string]string {
	t.Helper()
	var lock sync.Mutex
	sent := make(map[string]string)
	err := s.deliverNotices(t.Context(), c, st, now, noticeCondition(c, st, now), func(_ context.Context, dst notify.Target, msg string) error {
		lock.Lock()
		defer lock.Unlock()
		if _, ok := sent[dst.Kind]; ok {
			t.Errorf("duplicate batch for %s", dst.Kind)
		}
		sent[dst.Kind] = msg
		if dst.Kind == fail {
			return errors.New("synthetic delivery failure")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return sent
}

func TestNoticeRulesRemovedDuringRetry(t *testing.T) {
	s, _ := noticeRuleFixture(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r := noticeRuleInput{Name: "流量", Metric: "rx", Threshold: 1, Scope: "all", Enabled: true, NotifyRecovery: true}
	runNoticeRuleCommand(t, s, base, noticeRuleCommand{Action: "create", Rule: &r})
	c := noticeSettings{Enabled: true, Threshold: 90, Channels: []noticeChannel{{Enabled: true, Destination: notify.Target{Kind: "webhook"}}}}
	a := spec.NodeStatus{ID: "a", Online: true, Enrolled: true, RXRate: 125000}
	ix := a
	ix.ID = "ix"
	tick := func(seconds int, fail string) string {
		return mockNoticeTick(t, s, c, base.Add(time.Duration(seconds)*time.Second), spec.State{Nodes: []spec.NodeStatus{a, ix}}, fail)["webhook"]
	}
	if got := tick(0, ""); strings.Count(got, "告警 · ") != 2 {
		t.Fatal(got)
	}
	a.RXRate, ix.RXRate = 0, 0
	if got := tick(30, "webhook"); strings.Count(got, "已解除") != 2 {
		t.Fatal(got)
	}
	a.Enrolled = false
	if got := tick(60, ""); got != "" {
		t.Fatal(got)
	}
	if got := tick(330, ""); !strings.Contains(got, "已解除 · 流量 · ix") || strings.Contains(got, " · a · ") {
		t.Fatal(got)
	}
	if got := tick(360, ""); got != "" {
		t.Fatal(got)
	}
}

func TestNoticeRulesScopeAndRoleChange(t *testing.T) {
	s, guest := noticeRuleFixture(t)
	admin := guest.login(t)
	admin.call(t, "POST /staff", `{"username":"alice","role":"observer","password":"alice-login-test","mfa":false}`, 200)
	alice := loginStaff(t, guest, staffCredentials)
	checkAccess := func(client webClient, want int) {
		t.Helper()
		for _, path := range []string{"GET /notifications/rules", "GET /notifications/history?rule_id=r1", "POST /notifications/history/delete", "POST /notifications/rules"} {
			body := ""
			if strings.HasPrefix(path, "POST") {
				body = `{"action":"delete","version":2,"id":"r1"}`
			}
			client.call(t, path, body, want)
		}
	}
	base := time.Now().UTC()
	r := noticeRuleInput{Name: "测试", Metric: "rx", Threshold: 1, Scope: "include", Nodes: []string{"a"}, Enabled: true, NotifyRecovery: true}
	runNoticeRuleCommand(t, s, base, noticeRuleCommand{Action: "create", Rule: &r})
	checkAccess(alice, 403)
	admin.call(t, "POST /staff/alice/grant", `{"version":1,"role":"custom","permissions":["observe.read","audit.read"]}`, 200)
	checkAccess(alice, 401)
	checkAccess(loginStaff(t, guest, staffCredentials), 403)
	for _, scope := range []string{"read", "write"} {
		raw, _ := admin.call(t, "POST /keys", fmt.Sprintf(`{"name":"test-%s","scope":%q}`, scope, scope), 200)
		var key struct{ Token string }
		if err := json.Unmarshal(raw, &key); err != nil || key.Token == "" {
			t.Fatal("missing test token")
		}
		client := admin
		client.token = key.Token // Explicit API scope takes precedence over the admin session.
		checkAccess(client, 403)
	}
	c := noticeSettings{Enabled: true, Threshold: 90, Channels: []noticeChannel{{Enabled: true, Destination: notify.Target{Kind: "webhook"}}}}
	a := spec.NodeStatus{ID: "a", Online: true, Enrolled: true, RXRate: 125000}
	ix := a
	ix.ID = "ix"
	tick := func(seconds int) string {
		return mockNoticeTick(t, s, c, base.Add(time.Duration(seconds)*time.Second), spec.State{Nodes: []spec.NodeStatus{a, ix}}, "")["webhook"]
	}
	if got := tick(0); !strings.Contains(got, "告警 · 测试 · a") || strings.Contains(got, "ix") {
		t.Fatal(got)
	}
	r.Scope = "exclude"
	runNoticeRuleCommand(t, s, base.Add(10*time.Second), noticeRuleCommand{Action: "update", ID: "r1", Rule: &r})
	if got := tick(30); !strings.Contains(got, "告警 · 测试 · ix") || strings.Contains(got, " · a · ") || strings.Contains(got, "已解除") {
		t.Fatal(got)
	}
	if got := tick(60); got != "" {
		t.Fatal(got)
	}
	raw, _ := admin.call(t, "GET /notifications/history?rule_id=r1", "", 200)
	var h noticeHistoryPage
	if err := json.Unmarshal(raw, &h); err != nil || h.Total != 2 || h.Open != 1 || h.Items[0].Node != "ix" || h.Items[1].Node != "a" || h.Items[1].Reason != "changed" {
		t.Fatal(err, h)
	}
}

func TestNoticeRulesRestartChannels(t *testing.T) {
	// Start without any providers. The two fake destinations exist only in
	// memory, so even on reopen no worker can contact a delivery service.
	s, _ := noticeRuleFixture(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := noticeSettings{Enabled: true, Threshold: 90}
	for _, kind := range []string{"telegram", "webhook"} {
		c.Channels = append(c.Channels, noticeChannel{Enabled: true, Destination: notify.Target{Kind: kind}})
	}
	r := noticeRuleInput{Name: "压力", Metric: "cpu", Threshold: 80, Scope: "all", Enabled: true, NotifyRecovery: true, Duration: 60, Recovery: 60}
	runNoticeRuleCommand(t, s, base, noticeRuleCommand{Action: "create", Rule: &r})
	reopen := func() {
		t.Helper()
		opts := s.options
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		next, err := Open(opts)
		if err != nil {
			t.Fatal(err)
		}
		next.stop()
		next.workers.Wait()
		t.Cleanup(func() { next.Close() })
		s = next
	}
	tick := func(seconds, sampled int, value float64, fail string, want map[string]string) {
		t.Helper()
		now := base.Add(time.Duration(seconds) * time.Second)
		st := spec.State{Nodes: []spec.NodeStatus{{ID: "a", Online: true, Enrolled: true, Resources: &spec.Resources{SampledAt: base.Add(time.Duration(sampled) * time.Second), CPU: &value}}}}
		sent := mockNoticeTick(t, s, c, now, st, fail)
		if len(sent) != len(want) {
			t.Fatalf("t=%d: got %v, want %v", seconds, sent, want)
		}
		for kind, part := range want {
			if !strings.Contains(sent[kind], part) {
				t.Fatal(seconds, sent, want)
			}
		}
	}
	both := func(text string) map[string]string { return map[string]string{"telegram": text, "webhook": text} }
	tick(0, 0, 95, "", nil)
	reopen()
	tick(30, 0, 95, "", nil)
	tick(60, 0, 95, "", nil)
	tick(90, 90, 95, "webhook", both("告警 · 压力"))
	reopen()
	tick(120, 120, 92, "", nil)
	runNoticeRuleCommand(t, s, base.Add(130*time.Second), noticeRuleCommand{Action: "silence", ID: "r1", Minutes: 1})
	reopen()
	tick(160, 160, 92, "", nil)
	tick(190, 190, 90, "", map[string]string{"webhook": "告警 · 压力"})
	tick(220, 220, 90, "", nil)
	tick(250, 250, 5, "", nil)
	reopen()
	tick(280, 280, 5, "", nil)
	tick(310, 310, 5, "webhook", both("已解除 · 压力"))
	reopen()
	tick(609, 609, 5, "", nil)
	tick(610, 610, 5, "", map[string]string{"webhook": "已解除 · 压力"})
	tick(640, 640, 5, "", nil)
	tick(670, 670, 95, "", nil)
	reopen()
	tick(761, 761, 95, "", nil)
	tick(821, 821, 95, "", both("告警 · 压力"))
	var closed []noticeIncident
	if err := persist.Load(s.db, noticeHistoryKey, &closed); err != nil || len(closed) != 1 || closed[0].Reason != "recovered" || closed[0].ID != 1 {
		t.Fatal(err, closed)
	}
	tr, err := loadNoticeTracker(s.db)
	if err != nil || tr.Sequence != 2 || len(tr.Watches) != 1 || !tr.Watches["rule/r1/a"].Since.Equal(base.Add(761*time.Second)) {
		t.Fatal(err, tr)
	}
}

func TestNoticeRulesMetricFeedback(t *testing.T) {
	s, guest := noticeRuleFixture(t)
	admin := guest.login(t)
	for _, tc := range []struct {
		metric             string
		threshold          float64
		duration, recovery int
		want               []string
	}{
		{"cpu", 101, 0, 0, []string{"CPU", "100%"}},
		{"memory", 0, 0, 0, []string{"内存", "100%"}},
		{"disk", -1, 0, 0, []string{"磁盘", "100%"}},
		{"rx", 10000001, 0, 0, []string{"下行", "10000000 Mbit/s"}},
		{"tx", 0, 0, 0, []string{"上行", "10000000 Mbit/s"}},
		{"bandwidth", -1, 0, 0, []string{"双向合计", "10000000 Mbit/s"}},
		{"offline", 1, 0, 0, []string{"离线", "threshold", "0"}},
		{"not-a-metric", 1, 0, 0, []string{"metric", "cpu", "offline"}},
		{"disk", 90, 86401, 0, []string{"duration_seconds", "86400"}},
		{"cpu", 90, 0, -1, []string{"recovery_seconds", "86400"}},
	} {
		cmd := noticeRuleCommand{Action: "create", Version: 1, Rule: &noticeRuleInput{Name: "检查", Scope: "all", Enabled: true, Metric: tc.metric, Threshold: tc.threshold, Duration: tc.duration, Recovery: tc.recovery}}
		raw, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := admin.call(t, "POST /notifications/rules", string(raw), 422)
		for _, part := range tc.want {
			if !strings.Contains(string(out), part) {
				t.Errorf("%s: missing %q in %s", tc.metric, part, out)
			}
		}
	}
	cfg, err := loadNoticeRules(s.db)
	if err != nil || len(cfg.Rules) != 0 || cfg.Version != 1 {
		t.Fatal(err, cfg)
	}
}

func TestNoticeRulesBurstRetention(t *testing.T) {
	const rules, nodes = 64, 64
	s, guest := noticeRuleFixture(t)
	admin := guest.login(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range rules {
		r := noticeRuleInput{Name: fmt.Sprintf("级别%02d", i+1), Metric: "rx", Threshold: float64(i + 1), Scope: "all", Enabled: true, NotifyRecovery: true}
		runNoticeRuleCommand(t, s, base, noticeRuleCommand{Action: "create", Rule: &r})
	}
	admin.call(t, "POST /notifications/rules", `{"version":65,"action":"create","rule":{"name":"超限","scope":"all","metric":"offline","enabled":true}}`, 422)
	c := noticeSettings{Enabled: true, Threshold: 90, Channels: []noticeChannel{{Enabled: true, Destination: notify.Target{Kind: "webhook"}}}}
	st := spec.State{Nodes: make([]spec.NodeStatus, nodes)}
	for i := range st.Nodes {
		st.Nodes[i] = spec.NodeStatus{ID: fmt.Sprintf("host-%03d", i), Online: true, Enrolled: true, RXRate: 125000 * rules}
	}
	tick := func(seconds int, prefix string) {
		t.Helper()
		start := time.Now()
		got := mockNoticeTick(t, s, c, base.Add(time.Duration(seconds)*time.Second), st, "")["webhook"]
		t.Logf("%d rules × %d nodes, t=%ds, evaluation and mock delivery %s", rules, nodes, seconds, time.Since(start))
		if prefix == "" {
			if got != "" {
				t.Fatal("unexpected resend", got)
			}
			return
		}
		if strings.Count(got, prefix) != 18 || !strings.Contains(got, fmt.Sprintf("另有 %d 条", rules*nodes-18)) {
			t.Fatal(got)
		}
	}
	page := func(query string) noticeHistoryPage {
		t.Helper()
		raw, _ := admin.call(t, "GET /notifications/history?"+query, "", 200)
		var result noticeHistoryPage
		if err := json.Unmarshal(raw, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	tick(0, "告警 · ")
	tick(30, "")
	if p := page("status=open&size=12&page=1000000"); p.Total != rules*nodes || p.Open != p.Total || len(p.Items) != 4 || p.Items[3].ID != 1 {
		t.Fatal(p)
	}
	if p := page("status=open&rule_id=r64&size=100"); p.Total != nodes || p.Open != nodes || p.Items[0].ID != rules*nodes {
		t.Fatal(p)
	}
	for i := range st.Nodes {
		st.Nodes[i].RXRate = 0
	}
	tick(60, "已解除 · ")
	tick(90, "")
	if p := page("status=closed&size=100&page=10"); p.Total != noticeHistoryLimit || p.Open != 0 || len(p.Items) != 100 || p.Items[99].ID != rules*nodes-noticeHistoryLimit+1 {
		t.Fatal(p)
	}
	if p := page("status=open"); p.Total != 0 || p.Open != 0 {
		t.Fatal(p)
	}
}

func TestNoticeRulesIndependentSilenceAndCounts(t *testing.T) {
	s, guest := noticeRuleFixture(t)
	admin := guest.login(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r := noticeRuleInput{Name: "预警", Metric: "cpu", Threshold: 80, Scope: "all", Enabled: true, NotifyRecovery: true, Duration: 30, Recovery: 30}
	runNoticeRuleCommand(t, s, base, noticeRuleCommand{Action: "create", Rule: &r})
	r.Name, r.Threshold, r.Duration, r.Recovery = "紧急", 90, 0, 0
	runNoticeRuleCommand(t, s, base, noticeRuleCommand{Action: "create", Rule: &r})
	runNoticeRuleCommand(t, s, base, noticeRuleCommand{Action: "silence", ID: "r1", Minutes: 1})
	c := noticeSettings{Enabled: true, Threshold: 90, Channels: []noticeChannel{{Enabled: true, Destination: notify.Target{Kind: "webhook"}}}}
	if err := persist.Save(s.db, "notifications", c); err != nil {
		t.Fatal(err)
	}
	tick := func(seconds int, value float64, want, first, second string) {
		t.Helper()
		now := base.Add(time.Duration(seconds) * time.Second)
		st := spec.State{Revision: 1, Nodes: []spec.NodeStatus{{ID: "a", Online: true, Enrolled: true, Resources: &spec.Resources{SampledAt: now, CPU: &value}}}}
		msg := mockNoticeTick(t, s, c, now, st, "")["webhook"]
		if (want == "" && msg != "") || !strings.HasPrefix(msg, want) || strings.Contains(msg, "\n") {
			t.Fatal(seconds, msg, want)
		}
		raw, _ := admin.call(t, "GET /notifications/rules", "", 200)
		var data struct {
			Channels int
			Checked  time.Time `json:"checked_at"`
			Counts   map[string]map[string]int
		}
		if err := json.Unmarshal(raw, &data); err != nil || data.Channels != 1 || !data.Checked.Equal(now) {
			t.Fatal(err, data)
		}
		for id, state := range map[string]string{"r1": first, "r2": second} {
			counts := data.Counts[id]
			if state == "" && len(counts) != 0 || state != "" && (len(counts) != 1 || counts[state] != 1) {
				t.Fatalf("at %ds %s=%v, want %q", seconds, id, counts, state)
			}
		}
	}
	tick(0, 95, "告警 · 紧急", "pending", "open")
	tick(30, 95, "", "open", "open")
	tick(60, 95, "告警 · 预警", "open", "open")
	runNoticeRuleCommand(t, s, base.Add(70*time.Second), noticeRuleCommand{Action: "silence", ID: "r2", Minutes: 1})
	tick(90, 70, "", "recovering", "")
	tick(120, 95, "", "open", "open")
	tick(130, 95, "告警 · 紧急", "open", "open")
	tick(160, 70, "已解除 · 紧急", "recovering", "")
	// A stale catalog that no longer lists this node must not archive the
	// remaining event or advance the checkpoint.
	_, err := s.evaluateNoticeRules(spec.State{Revision: 2}, base.Add(170*time.Second), map[string]string{}, nil)
	var conflict *fail
	if !errors.As(err, &conflict) || conflict.code != 409 {
		t.Fatal(err)
	}
	tr, err := loadNoticeTracker(s.db)
	if err != nil || !tr.CheckedAt.Equal(base.Add(160*time.Second)) || len(tr.Watches) != 1 {
		t.Fatal(err, tr)
	}
	tick(190, 70, "已解除 · 预警", "", "")
	tick(220, 70, "", "", "")
	noticeDispatch.Lock()
	defer noticeDispatch.Unlock()
	admin.call(t, "POST /notifications/rules", `{"version":5,"action":"delete","id":"r1"}`, 409)
	admin.call(t, "POST /notifications/history/delete", `{"id":1}`, 409)
	admin.call(t, "GET /notifications/history", "", 200)
}
