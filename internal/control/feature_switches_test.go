package control

import (
	"database/sql"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestFeatureSwitchScopeAndLifecycle(t *testing.T) {
	s, _ := fixture(t)
	a := join(t, s, "a")
	b := join(t, s, "ix")
	lifecycleBeat(t, s, a, "v2.9.1", nil)
	lifecycleBeat(t, s, b, "v2.9.1", nil)
	guest := testConsole(t, s)
	guest.call(t, "GET /features", "", 401)
	admin := guest.login(t)
	admin.call(t, "POST /staff", `{"username":"alice","password":"alice-login-test","role":"observer","mfa":false}`, 200)
	staff := loginStaff(t, guest, staffCredentials)
	staff.call(t, "GET /features", "", 403)
	staff.call(t, "POST /features", "{}", 403)
	var p featureView
	get := func() {
		t.Helper()
		raw, _ := admin.call(t, "GET /features", "", 200)
		p = featureView{}
		if e := json.Unmarshal(raw, &p); e != nil || p.Review == "" || p.Nodes == nil || p.Disabled == nil {
			t.Fatalf("GET %s: %v", raw, e)
		}
	}
	get()
	if len(p.Nodes) > 0 || len(p.Disabled) != 0 {
		t.Fatal("unexpected default restrictions")
	}
	stale := p.Review
	update := func(id string, disabled []string, want int) {
		t.Helper()
		body := map[string]any{"review": p.Review, "node": id, "disabled": disabled}
		raw := lifecyclePost(t, admin, "/features", body, want)
		if want == 200 {
			var next featureView
			if json.Unmarshal(raw, &next) != nil || next.Revision != p.Revision+1 || next.Review == p.Review {
				t.Fatal(string(raw))
			}
			get()
			if p.Review != next.Review {
				t.Fatal("changed on read")
			}
		}
	}
	for _, list := range [][]string{nil, {"bogus"}, {"trace", "trace"}} {
		update("", list, 422)
	}
	admin.call(t, "POST /features", requestJSON(t, map[string]any{"review": stale, "node": "", "disabled": []string{}, "password": "wrong", "confirm": true}), 403)
	update("missing", []string{"trace"}, 404)
	// Exercise stale approvals across sessions without spending the entire
	// six-attempt reauthentication budget on a single browser.
	admin = guest.login(t)
	update("", []string{"bbr-persist", "speed"}, 200)
	update("a", []string{"updates", "trace"}, 200)
	lifecyclePost(t, admin, "/features", map[string]any{"review": stale, "node": "a", "disabled": []string{}}, 409)
	if !slices.Equal(p.Disabled, []string{"bbr-persist", "speed"}) || p.allow("ix", "trace") != nil || p.allow("a", "trace") == nil || p.allow("ix", "speed") == nil || p.bbr("ix", true) == nil || p.bbr("ix", false) != nil {
		t.Fatalf("incorrect merged policy: %+v", p)
	}
	if e := guardControllerTarget(s.db, "v2.10.0"); e == nil || !strings.Contains(e.Error(), "节点功能限制") {
		t.Fatal(e)
	}
	// Race instrumentation can take longer than an offline window across
	// multiple real bcrypt approvals. Simulate the next authenticated beats.
	lifecycleBeat(t, s, a, "v2.9.1", nil)
	lifecycleBeat(t, s, b, "v2.9.1", nil)
	admin.call(t, "GET /maintenance/preflight/a", "", 403)
	admin.call(t, "GET /maintenance/preflight/ix", "", 200)
	req := maintRequest{Action: "upgrade", Version: "v2.10.0", Nodes: []string{"ix", "a"}}
	admin.call(t, "POST /maintenance", requestJSON(t, req), 403)
	if err := s.db.Update(func(tx *sql.Tx) error {
		tasks, e := pendingMaintenance(tx)
		if len(tasks) != 0 {
			t.Fatal("partial batch", tasks)
		}
		return e
	}); err != nil {
		t.Fatal(err)
	}
	update("a", []string{}, 200)
	if _, ok := p.Nodes["a"]; ok || p.allow("a", "speed") == nil {
		t.Fatal("global restriction lost")
	}
	update("", []string{}, 200)
	lifecycleBeat(t, s, a, "v2.9.1", nil)
	lifecycleBeat(t, s, b, "v2.9.1", nil)
	admin.call(t, "POST /maintenance", requestJSON(t, req), 200)
}

func TestFeatureSwitchActionBoundaries(t *testing.T) {
	p := featurePolicy{Nodes: map[string][]string{"a": {"stream", "wireguard", "nftables", "iptables", "fxp-plain"}}}
	tls := spec.Listener{NodeID: "a", ID: "tcp", Driver: "fxp-v3", FXP: &spec.FXPLink{V3Transport: "tls"}}
	if p.listeners("a", nil, []spec.Listener{tls}) != nil {
		t.Fatal("TLS affected by opt-out of cleartext")
	}
	for _, l := range []spec.Listener{
		{Driver: "nginx"}, {WireGuard: "site"}, {Driver: "nftables"}, {Driver: "iptables-managed"}, {Driver: "fxp-v3", FXP: &spec.FXPLink{V3Transport: "ws"}},
	} {
		l.ID = "existing"
		plan := []spec.Listener{l}
		if p.listeners("a", nil, plan) == nil || p.listeners("ix", nil, plan) != nil || p.listeners("a", plan, plan) != nil || p.listeners("a", plan, nil) != nil {
			t.Fatal("existing listeners and deletion should be preserved", l)
		}
	}
	s, _ := fixture(t)
	if err := s.db.Update(func(tx *sql.Tx) error {
		f, err := readFeatures(tx)
		if err != nil {
			return err
		}
		for key := range featureNames {
			if f.allow("a", key) != nil {
				t.Fatalf("%s disabled by default", key)
			}
			f.Disabled = append(f.Disabled, key)
			if f.allow("a", key) == nil {
				t.Fatalf("%s global restriction ignored", key)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestFeatureSwitchNoImplicitBotActivity(t *testing.T) {
	var p botPolicy
	for _, suffix := range []string{"USER_ALLOW_WRITES", "ADMIN_ALLOW_ACTIONS", "ADMIN_ALLOW_DRAFTS"} {
		k := botVar("telegram", suffix)
		t.Setenv(k, "0")
		if botGrant("telegram", suffix) {
			t.Fatal("local restriction ignored")
		}
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
		if !botGrant("telegram", suffix) {
			t.Fatal("web authorization unavailable")
		}
	}
	if p.legacyTelegramWrite() || p.Telegram.draftsAllowed("telegram") {
		t.Fatal("business actions were implicitly enabled")
	}
	p.Version = 1
	allow := true
	p.Telegram = botChannel{Personal: true, Writes: true, Drafts: &allow}
	if !p.legacyTelegramWrite() || !p.Telegram.draftsAllowed("telegram") {
		t.Fatal("explicit panel authorization unavailable")
	}
	t.Setenv("HOPAXIS_TELEGRAM_ADMIN_ALLOW_DRAFTS", "")
	if p.Telegram.draftsAllowed("telegram") {
		t.Fatal("empty local override widened")
	}
}
