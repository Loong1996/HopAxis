package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/notify"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Stop the scheduler before installing any fake channel. All deliveries are
// in-process callbacks; even a test paused for debugging cannot send.
func noticeRuleFixture(t *testing.T) (*Server, webClient) {
	t.Helper()
	selectFixtureStore(t)
	s, _ := fixture(t)
	client := testConsole(t, s)
	s.stop()
	s.workers.Wait()
	return s, client
}

func runNoticeRuleCommand(t *testing.T, s *Server, now time.Time, cmd noticeRuleCommand) {
	t.Helper()
	cfg, err := loadNoticeRules(s.db)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Version = cfg.Version
	if err := s.changeNoticeRule(cmd, now); err != nil {
		t.Fatal(err)
	}
}

func TestNoticeRulesAPI(t *testing.T) {
	_, guest := noticeRuleFixture(t)
	guest.call(t, "GET /notifications/rules", "", 401)
	guest.call(t, "POST /notifications/rules", "{}", 401)
	guest.call(t, "GET /notifications/history", "", 401)
	guest.call(t, "POST /notifications/history/delete", "{}", 401)
	admin := guest.login(t)
	get := func() noticeRules {
		t.Helper()
		raw, _ := admin.call(t, "GET /notifications/rules", "", 200)
		var cfg noticeRules
		if err := json.Unmarshal(raw, &cfg); err != nil || strings.Contains(string(raw), "10.1.0.") || strings.Contains(string(raw), "secret") {
			t.Fatal(err, string(raw))
		}
		return cfg
	}
	post := func(cmd noticeRuleCommand, want int) {
		t.Helper()
		raw, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		admin.call(t, "POST /notifications/rules", string(raw), want)
	}
	if cfg := get(); cfg.Version != 1 || len(cfg.Rules) != 0 {
		t.Fatal(cfg)
	}
	admin.call(t, "POST /notifications/rules", `{"action":"create","rule":{"metric":"cpu","threshold":"90"}}`, 400)
	admin.call(t, "POST /notifications/history/delete", `{"id":"one"}`, 400)
	admin.call(t, "POST /notifications/history/delete", `{"id":0}`, 422)
	r := noticeRuleInput{Name: " 主机负载 ", Metric: "cpu", Enabled: true, Scope: "include", Nodes: []string{"ix", "a"}, Threshold: 91.5, Duration: 30, Recovery: 60, NotifyRecovery: true}
	cmd := noticeRuleCommand{Version: 1, Action: "create", Rule: &r}
	for _, bad := range []func(*noticeRuleInput){
		func(r *noticeRuleInput) { r.Name = "line\nother" },
		func(r *noticeRuleInput) { r.Metric = "unknown" },
		func(r *noticeRuleInput) { r.Scope = "all" },
		func(r *noticeRuleInput) { r.Scope = "unknown" },
		func(r *noticeRuleInput) { r.Nodes = []string{"a", "a"} },
		func(r *noticeRuleInput) { r.Nodes = []string{"nonexistent"} },
		func(r *noticeRuleInput) { r.Nodes = nil },
		func(r *noticeRuleInput) { r.Duration = -1 },
		func(r *noticeRuleInput) { r.Recovery = 86401 },
		func(r *noticeRuleInput) { r.Threshold = 100.1 },
		func(r *noticeRuleInput) { r.Metric = "rx"; r.Threshold = 0 },
		func(r *noticeRuleInput) { r.Metric = "offline" },
	} {
		invalid := r
		bad(&invalid)
		post(noticeRuleCommand{Version: 1, Action: "create", Rule: &invalid}, 422)
	}
	post(cmd, 200)
	post(cmd, 409)
	cfg := get()
	if cfg.Version != 2 || len(cfg.Rules) != 1 || cfg.Rules[0].Name != "主机负载" || cfg.Rules[0].Nodes[0] != "a" {
		t.Fatal(cfg)
	}
	cmd.Version = 2
	post(cmd, 409)
	id := cfg.Rules[0].ID
	post(noticeRuleCommand{Action: "unknown", ID: id, Version: 2}, 422)
	post(noticeRuleCommand{Action: "resume", ID: id, Version: 2, Minutes: 1}, 422)
	post(noticeRuleCommand{Action: "silence", ID: id, Version: 2, Minutes: 0}, 422)
	post(noticeRuleCommand{Action: "silence", ID: id, Version: 2, Minutes: 1}, 200)
	if !get().Rules[0].silenced(time.Now()) {
		t.Fatal("silence not active")
	}
	post(noticeRuleCommand{Action: "resume", ID: id, Version: 3}, 200)
	r.Metric = "tx"
	r.Threshold = 500
	post(noticeRuleCommand{Action: "update", ID: id, Version: 4, Rule: &r}, 200)
	post(noticeRuleCommand{Action: "disable", ID: id, Version: 5}, 200)
	if get().Rules[0].Enabled {
		t.Fatal("disable")
	}
	post(noticeRuleCommand{Action: "enable", ID: id, Version: 6}, 200)
	post(noticeRuleCommand{Action: "delete", ID: id, Version: 7}, 200)
	if cfg = get(); cfg.Version != 8 || len(cfg.Rules) != 0 {
		t.Fatal(cfg)
	}
	post(noticeRuleCommand{Action: "delete", ID: id, Version: 8}, 404)
	admin.call(t, "GET /notifications/history?size=101", "", 422)
	admin.call(t, "GET /notifications/history?page=0", "", 422)
	admin.call(t, "GET /notifications/history?status=typo", "", 422)
	appTestChange(t, admin, "disable", "notifications")
	admin.call(t, "GET /notifications/rules", "", 404)
	admin.call(t, "GET /notifications/history", "", 404)
}

func TestNoticeRulesMetrics(t *testing.T) {
	now := time.Now().UTC()
	v := 90.5
	n := spec.NodeStatus{Enrolled: true, Online: true, LastSeen: &now, RXRate: 1250000, TXRate: 2500000,
		Resources: &spec.Resources{SampledAt: now, CPU: &v, Memory: &v, Disk: &v}}
	for metric, want := range map[string]float64{"cpu": v, "memory": v, "disk": v, "rx": 10, "tx": 20, "bandwidth": 30} {
		r := noticeRule{noticeRuleInput: noticeRuleInput{Metric: metric, Threshold: want}}
		if got, high, ok := r.reading(n, now); !ok || !high || got != want {
			t.Fatal(metric, got, high, ok)
		}
		r.Threshold += .05
		if _, high, ok := r.reading(n, now); !ok || high {
			t.Fatal(metric, high, ok)
		}
	}
	r := noticeRule{noticeRuleInput: noticeRuleInput{Metric: "offline"}}
	n.Online = false
	if _, high, ok := r.reading(n, now); !ok || !high {
		t.Fatal("offline")
	}
	n.LastSeen = nil
	if _, _, ok := r.reading(n, now); ok {
		t.Fatal("never seen")
	}
	n.Online = true
	n.MeterError = "raw internal diagnostics"
	r.Metric = "tx"
	if _, _, ok := r.reading(n, now); ok {
		t.Fatal("meter unavailable")
	}
	r.Metric = "cpu"
	n.Online = false
	if _, _, ok := r.reading(n, now); ok {
		t.Fatal("offline resource reading")
	}
	n.Online = true
	for _, value := range []*float64{nil, new(-1.0), new(100.1)} {
		n.Resources.CPU = value
		if _, _, ok := r.reading(n, now); ok {
			t.Fatal("missing or out-of-range CPU reading")
		}
	}
	n.Resources.CPU = &v
	for _, at := range []time.Time{now.Add(-3 * time.Minute), now.Add(time.Minute)} {
		n.Resources.SampledAt = at
		if _, _, ok := r.reading(n, now); ok {
			t.Fatal("invalid sample time")
		}
	}
}

func TestNoticeRulesWindowAndHistory(t *testing.T) {
	s, guest := noticeRuleFixture(t)
	admin := guest.login(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r := noticeRuleInput{Name: "CPU 预警", Enabled: true, Metric: "cpu", Scope: "include", Nodes: []string{"a"}, Threshold: 80, Duration: 60, Recovery: 60, NotifyRecovery: true}
	runNoticeRuleCommand(t, s, base, noticeRuleCommand{Action: "create", Rule: &r})
	r.Metric, r.Name, r.Scope = "memory", "内存预警", "exclude"
	runNoticeRuleCommand(t, s, base, noticeRuleCommand{Action: "create", Rule: &r})
	c := noticeSettings{Threshold: 90, Enabled: true, Channels: []noticeChannel{{Enabled: true, Destination: notify.Target{Kind: "webhook"}}}}
	var logs []string
	check := func(sec int, v float64, want int) {
		t.Helper()
		now := base.Add(time.Duration(sec) * time.Second)
		st := spec.State{Catalog: spec.Catalog{Nodes: []spec.Node{{ID: "a", Name: "host-secret"}, {ID: "ix", Name: "host-secret"}}}}
		a := spec.NodeStatus{ID: "a", Enrolled: true, Online: true, Resources: &spec.Resources{SampledAt: now, CPU: &v, Public: []string{"192.0.2.1"}}}
		b := spec.NodeStatus{ID: "ix", Enrolled: true, Online: true, Resources: &spec.Resources{SampledAt: now, Memory: &v}}
		if v < 0 {
			a.Resources = nil
			b.Resources = nil
		}
		st.Nodes = []spec.NodeStatus{a, b}
		if err := s.deliverNotices(t.Context(), c, st, now, noticeCondition(c, st, now), func(_ context.Context, _ notify.Target, msg string) error {
			logs = append(logs, msg)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if len(logs) != want {
			t.Fatalf("%ds: %v", sec, logs)
		}
	}
	check(0, 95, 0)
	check(30, -1, 0)
	check(60, 95, 0)
	check(180, 93, 0) // Interrupted by a long gap.
	check(210, 94, 0)
	check(240, 99, 1)
	check(270, 92, 1)
	if strings.Count(logs[0], "告警 · ") != 2 || !strings.Contains(logs[0], "CPU 预警 · a") || !strings.Contains(logs[0], "内存预警 · ix") || strings.Contains(logs[0], "host-secret") {
		t.Fatal(logs)
	}
	history := func(query string) noticeHistoryPage {
		t.Helper()
		b, _ := admin.call(t, "GET /notifications/history?"+query, "", 200)
		var out noticeHistoryPage
		if err := json.Unmarshal(b, &out); err != nil || strings.Contains(string(b), "host-secret") || strings.Contains(string(b), "192.0.2.1") {
			t.Fatal(err, string(b))
		}
		return out
	}
	a, b := history("size=1"), history("size=1&page=2")
	if a.Total != 2 || a.Open != 2 || len(a.Items) != 1 || len(b.Items) != 1 || a.Items[0].ID <= b.Items[0].ID || b.Items[0].Value != 99 {
		t.Fatal(a, b)
	}
	admin.call(t, "POST /notifications/history/delete", `{"id":1}`, 404)
	check(300, 5, 1)
	check(330, -1, 1)
	check(360, 2, 1)
	check(390, 91, 1)
	check(420, 10, 1)
	check(450, 10, 1)
	check(480, 10, 2)
	check(510, 10, 2)
	if strings.Count(logs[1], "已解除") != 2 {
		t.Fatal(logs)
	}
	if h := history("rule_id=r1&status=closed"); h.Total != 1 || h.Items[0].Reason != "recovered" || !h.Items[0].Since.Equal(base.Add(180*time.Second)) {
		t.Fatal(h)
	}
	if h := history("status=open"); h.Total != 0 {
		t.Fatal(h)
	}
	admin.call(t, "POST /notifications/history/delete", `{"id":1}`, 200)
	admin.call(t, "POST /notifications/history/delete", `{"id":1}`, 404)
	if h := history("page=99&size=1"); h.Total != 1 || h.Page != 1 {
		t.Fatal(h)
	}
}

func TestNoticeRulesSilenceRetryDelete(t *testing.T) {
	s, _ := noticeRuleFixture(t)
	base := time.Date(2026, 1, 1, 2, 0, 0, 0, time.UTC)
	r := noticeRuleInput{Name: "主机带宽", Metric: "rx", Threshold: 1, Scope: "all", Enabled: true, NotifyRecovery: true}
	runNoticeRuleCommand(t, s, base, noticeRuleCommand{Action: "create", Rule: &r})
	c := noticeSettings{Threshold: 90, Enabled: true, Daily: true, Channels: []noticeChannel{{Enabled: true, Destination: notify.Target{Kind: "webhook"}}}}
	if err := persist.Save(s.db, "notifications", c); err != nil {
		t.Fatal(err)
	}
	var logs []string
	check := func(seconds int, high bool, want int) {
		t.Helper()
		n := spec.NodeStatus{ID: "a", Enrolled: true, Online: true}
		if high {
			n.RXRate = 125000
		}
		st := spec.State{Nodes: []spec.NodeStatus{n}}
		if err := s.deliverNotices(t.Context(), c, st, base.Add(time.Duration(seconds)*time.Second), map[string]string{"other": "其他事项"}, func(_ context.Context, _ notify.Target, msg string) error {
			logs = append(logs, msg)
			if len(logs) == 1 {
				return errors.New("failed")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if len(logs) != want {
			t.Fatalf("%ds: %v", seconds, logs)
		}
	}
	change := func(seconds int, action string, minutes int) {
		t.Helper()
		runNoticeRuleCommand(t, s, base.Add(time.Duration(seconds)*time.Second), noticeRuleCommand{Action: action, ID: "r1", Minutes: minutes})
	}
	check(0, true, 1)
	change(10, "silence", 6)
	check(300, true, 2)
	if !strings.Contains(logs[0], "主机带宽") || !strings.Contains(logs[1], "日报") || !strings.Contains(logs[1], "其他事项") || strings.Contains(logs[1], "主机带宽") {
		t.Fatal(logs)
	}
	check(390, true, 3)
	change(400, "silence", 1)
	check(420, true, 3)
	change(440, "resume", 0)
	check(450, true, 3)
	check(480, false, 4)
	if !strings.Contains(logs[3], "已解除") {
		t.Fatal(logs)
	}
	change(490, "silence", 2)
	check(510, true, 4)
	check(540, false, 4)
	change(550, "resume", 0)
	check(570, false, 4)
	check(600, true, 5)
	change(610, "silence", 1)
	check(630, false, 5)
	check(690, false, 5)
	check(720, true, 6)
	change(730, "delete", 0)
	check(750, true, 6)
	var history []noticeIncident
	if err := persist.Load(s.db, noticeHistoryKey, &history); err != nil || len(history) != 4 || !history[1].Silenced || history[3].Reason != "deleted" {
		t.Fatal(err, history)
	}
}

func TestNoticeRulesOverlapAndEdit(t *testing.T) {
	s, _ := noticeRuleFixture(t)
	now := time.Now().UTC()
	r := noticeRuleInput{Name: "一级", Metric: "cpu", Scope: "include", Nodes: []string{"a"}, Enabled: true, Threshold: 80}
	runNoticeRuleCommand(t, s, now, noticeRuleCommand{Action: "create", Rule: &r})
	r.Name, r.Threshold, r.NotifyRecovery = "二级", 98, true
	runNoticeRuleCommand(t, s, now, noticeRuleCommand{Action: "create", Rule: &r})
	c := noticeSettings{Threshold: 90, Enabled: true, Channels: []noticeChannel{{Enabled: true, Destination: notify.Target{Kind: "webhook"}}}}
	if err := persist.Save(s.db, "notifications", c); err != nil {
		t.Fatal(err)
	}
	// Old channel cursors for the same host and metric must not turn into
	// recovery messages when a custom rule takes over.
	if err := persist.Save(s.db, "notification-state", noticeState{Open: map[string]string{"CPU/a": "old"}}); err != nil {
		t.Fatal(err)
	}
	var logs []string
	check := func(cpu float64, want int) {
		t.Helper()
		now = now.Add(30 * time.Second)
		other := 95.0
		st := spec.State{Catalog: spec.Catalog{Nodes: []spec.Node{{ID: "a", Name: "private"}, {ID: "ix", Name: "other"}}},
			Nodes: []spec.NodeStatus{
				{ID: "a", Enrolled: true, Online: true, Resources: &spec.Resources{SampledAt: now, CPU: &cpu}},
				{ID: "ix", Enrolled: true, Online: true, Resources: &spec.Resources{SampledAt: now, CPU: &other}},
			}}
		if err := s.deliverNotices(t.Context(), c, st, now, noticeCondition(c, st, now), func(_ context.Context, _ notify.Target, msg string) error {
			logs = append(logs, msg)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if len(logs) != want {
			t.Fatal(cpu, logs)
		}
	}
	check(95, 1)
	if strings.Contains(logs[0], "old") || strings.Contains(logs[0], "private") || !strings.Contains(logs[0], "other") || !strings.Contains(logs[0], "一级") {
		t.Fatal(logs)
	}
	check(99, 2)
	r.Name = "更名"
	runNoticeRuleCommand(t, s, now, noticeRuleCommand{Action: "update", ID: "r2", Rule: &r})
	check(99, 2)
	check(20, 3)
	if !strings.Contains(logs[2], "已解除 · 二级") || strings.Contains(logs[2], "一级") {
		t.Fatal(logs)
	}
	check(99, 4)
	r.Threshold = 100
	runNoticeRuleCommand(t, s, now, noticeRuleCommand{Action: "update", ID: "r2", Rule: &r})
	check(99, 4)
	runNoticeRuleCommand(t, s, now, noticeRuleCommand{Action: "disable", ID: "r1"})
	check(99, 4)
	var history []noticeIncident
	if err := persist.Load(s.db, noticeHistoryKey, &history); err != nil || len(history) != 4 || history[2].Reason != "changed" || history[3].Reason != "disabled" {
		t.Fatal(err, history)
	}
}

func TestNoticeRulesNoChannelsRetention(t *testing.T) {
	s, _ := noticeRuleFixture(t)
	now := time.Now().UTC()
	r := noticeRuleInput{Name: "管理离线", Metric: "offline", Scope: "all", Enabled: true}
	runNoticeRuleCommand(t, s, now, noticeRuleCommand{Action: "create", Rule: &r})
	if err := s.checkNotices(t.Context()); err != nil {
		t.Fatal(err)
	}
	tr, err := loadNoticeTracker(s.db)
	if err != nil || tr.CheckedAt.IsZero() {
		t.Fatal(err, tr)
	}
	last := now.Add(-time.Hour)
	st := spec.State{Nodes: []spec.NodeStatus{{ID: "a", Enrolled: true, LastSeen: &last}}}
	if err := s.deliverNotices(t.Context(), noticeSettings{}, st, now, map[string]string{}, nil); err != nil {
		t.Fatal(err)
	}
	tr, err = loadNoticeTracker(s.db)
	if err != nil || tr.Watches["rule/r1/a"].Event == nil {
		t.Fatal(err, tr)
	}
	if err := s.deliverNotices(t.Context(), noticeSettings{}, spec.State{}, now.Add(time.Minute), map[string]string{}, nil); err != nil {
		t.Fatal(err)
	}
	var history []noticeIncident
	if err := persist.Load(s.db, noticeHistoryKey, &history); err != nil || len(history) != 1 || history[0].Reason != "removed" {
		t.Fatal(err, history)
	}
	var closed []noticeIncident
	for i := range noticeHistoryLimit + 1 {
		closed = append(closed, noticeIncident{ID: uint64(i + 2)})
	}
	if err := s.db.Update(func(tx *sql.Tx) error { return (noticeTracker{}).save(tx, closed) }); err != nil {
		t.Fatal(err)
	}
	if err := persist.Load(s.db, noticeHistoryKey, &history); err != nil || len(history) != noticeHistoryLimit || history[0].ID != 3 {
		t.Fatal(err, len(history))
	}
}
