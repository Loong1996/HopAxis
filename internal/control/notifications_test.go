package control

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/notify"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestNoticeChannelAPI(t *testing.T) {
	s, _ := fixture(t)
	admin := testConsole(t, s).login(t)
	// No tests can reach a real provider, even if held for a debugger.
	s.stop()
	s.workers.Wait()
	prior := noticeSettings{Enabled: true, Hour: 1, Threshold: 90, Destination: notify.Target{Kind: "telegram", Recipient: "42", Secret: "123:example_token_abcdef"}}
	if err := persist.Save(s.db, "notifications", prior); err != nil {
		t.Fatal(err)
	}
	if err := persist.Save(s.db, "notification-state", noticeState{Open: map[string]string{"a": "offline"}}); err != nil {
		t.Fatal(err)
	}
	get := func() noticeSettings {
		t.Helper()
		b, _ := admin.call(t, "GET /notifications", "", 200)
		for _, secret := range []string{"example_token", "private-email", "secret-path", "private-hook"} {
			if strings.Contains(string(b), secret) {
				t.Fatal("credential leaked")
			}
		}
		var output struct {
			Config     noticeSettings
			Configured bool
			Status     map[string]struct{ Configured bool }
		}
		if err := json.Unmarshal(b, &output); err != nil || !output.Configured || !output.Status["telegram"].Configured || output.Config.Destination.Kind != "telegram" {
			t.Fatal(err, "invalid legacy projection")
		}
		return output.Config
	}
	c := get()
	if len(c.Channels) != 1 || !c.Enabled || c.Version != 1 {
		t.Fatal("legacy channel unavailable")
	}
	c.Channels = append(c.Channels,
		noticeChannel{true, notify.Target{Kind: "smtp", User: "admin@example.org", Recipient: "ops@example.org", Server: "smtp.example.org:465", Secret: "private-email"}},
		noticeChannel{true, notify.Target{Kind: "webhook", Secret: "https://host.invalid/secret-path"}},
		noticeChannel{true, notify.Target{Kind: "discord", Secret: "https://discord.com/api/webhooks/private-hook"}})
	save := func(c noticeSettings, want int) {
		t.Helper()
		b, e := json.Marshal(c)
		if e != nil {
			t.Fatal(e)
		}
		admin.call(t, "POST /notifications", string(b), want)
	}
	save(c, 200)
	save(c, 409)
	c = get()
	states, err := loadNoticeLedger(s.db, c)
	if err != nil || states["telegram"].Open["a"] != "offline" {
		t.Fatal("lost legacy cursor", err)
	}
	if len(c.Channels) != 4 || c.Version != 2 {
		t.Fatal("lost channels")
	}
	for i := range c.Channels {
		if c.Channels[i].Destination.Secret != "" {
			t.Fatal("secret returned")
		}
	}
	admin.call(t, "POST /notifications/test", "{}", 409)
	admin.call(t, "POST /notifications/test", `{"kind":"telegram","version":1}`, 409)
	admin.call(t, "POST /notifications", `{"threshold":91,"enabled":false}`, 409)
	c.Channels[1].Destination.Server = "other.invalid:465"
	save(c, 422)
	c = get()
	c.Channels[1].Enabled = false
	save(c, 200)
	admin.call(t, "POST /notifications/test", `{"kind":"smtp"}`, 409)
	cfg, err := s.noticeConfig()
	if err != nil || cfg.find("smtp").Destination.Secret != "private-email" || cfg.find("telegram").Destination.Secret != prior.Destination.Secret {
		t.Fatal("lost hidden credentials")
	}
	c = get()
	c.Channels[2] = c.Channels[1]
	save(c, 422)
	c = get()
	c.Channels[0].Destination.Recipient = "43"
	save(c, 200)
	states, err = loadNoticeLedger(s.db, c)
	if err != nil || len(states) != 0 {
		t.Fatal("sent old state to new recipient", err)
	}
}

func TestNoticePartialRetryAndRecovery(t *testing.T) {
	s, _ := fixture(t)
	now := time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC)
	c := noticeSettings{Enabled: true, Daily: true, Hour: 1}
	for _, k := range []string{"telegram", "discord", "smtp", "webhook"} {
		c.Channels = append(c.Channels, noticeChannel{Enabled: k != "smtp", Destination: notify.Target{Kind: k}})
	}
	logs := map[string][]string{}
	var mu sync.Mutex
	send := func(_ context.Context, d notify.Target, msg string) error {
		mu.Lock()
		defer mu.Unlock()
		logs[d.Kind] = append(logs[d.Kind], msg)
		if d.Kind == "webhook" && len(logs[d.Kind]) == 1 {
			return errors.New("offline")
		}
		return nil
	}
	check := func(elapsed time.Duration, open bool) {
		t.Helper()
		issues := map[string]string{}
		if open {
			issues["err"] = "连接离线"
		}
		if err := s.deliverNotices(t.Context(), c, spec.State{}, now.Add(elapsed), issues, send); err != nil {
			t.Fatal(err)
		}
	}
	check(0, true)
	states, e := loadNoticeLedger(s.db, c)
	if e != nil || states["webhook"].Pending == nil || states["telegram"].Day != "2026-01-01" || states["webhook"].Day != "" {
		t.Fatal("partial delivery status", e)
	}
	check(time.Minute, true)
	check(2*time.Minute, false)
	if len(logs["webhook"]) != 1 || len(logs["telegram"]) != 2 || len(logs["discord"]) != 2 {
		t.Fatal(logs)
	}
	check(5*time.Minute, false)
	check(6*time.Minute, false)
	check(7*time.Minute, false)
	if len(logs["webhook"]) != 3 || logs["webhook"][1] != logs["webhook"][0] || !strings.Contains(logs["webhook"][1], "日报") || !strings.Contains(logs["webhook"][2], "已解除") || strings.Contains(logs["webhook"][2], "日报") || len(logs["telegram"]) != 2 || len(logs["discord"]) != 2 || len(logs["smtp"]) != 0 {
		t.Fatal(logs)
	}
	states, e = loadNoticeLedger(s.db, c)
	if e != nil || states["webhook"].Pending != nil || states["webhook"].Error != "" || states["webhook"].Day != "2026-01-01" {
		t.Fatal(e, "retry cursor not cleared")
	}
}

func TestNoticeDailySurvivesLargeBatch(t *testing.T) {
	issues := map[string]string{}
	for i := range 30 {
		issues[string(rune('A'+i))] = "offline"
	}
	batch := noticeChanges(noticeSettings{Daily: true}, spec.State{}, time.Now().UTC(), issues, noticeState{})
	if batch == nil || !strings.Contains(batch.Message, "日报") || !strings.Contains(batch.Message, "另有 12 条") || strings.Count(batch.Message, "告警") != 18 {
		t.Fatal(batch)
	}
}
