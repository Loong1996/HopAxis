package control

import (
	"database/sql"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

func TestSelfExternalBoundPreview(t *testing.T) {
	f := selfBatchSite(t)
	invoke := func(cmd selfCommand, apply, allowed bool) any {
		t.Helper()
		f.mu.Lock()
		defer f.mu.Unlock()
		var result any
		e := f.db.Update(func(tx *sql.Tx) error {
			var e error
			result, e = f.selfExternal(tx, f.user, cmd, apply)
			return e
		})
		if allowed != (e == nil) {
			t.Fatalf("%s apply=%t expected=%t: %v", cmd.Action, apply, allowed, e)
		}
		return result
	}
	for _, raw := range []string{
		`{"action":"start","id":"x","target_host":""}`,
		`{"action":"stop","id":"x","proxy":"off"}`,
		`{"action":"create","destination_mode":"custom","destination":""}`,
		`{"action":"delete","id":"x","Proxy":"v1"}`,
		`{"action":"stop","action":"start","id":"x"}`,
		`{"action":"create","id":"x","proxy_receive":true}`,
	} {
		if _, e := decodeSelfCommand([]byte(raw)); e == nil {
			t.Fatal("accepted invalid raw command")
		}
	}
	cmd := selfCommandAt(t, f, "create")
	cmd.Template = selfHandle(f.user, "t", "tpl")
	cmd.Name = "用户自建"
	cmd.Source = "manual"
	cmd.DestinationMode = "custom"
	cmd.TargetHost = "45.244.171.3"
	cmd.TargetPort = 443
	cmd.Protocol = "tcp"
	cmd.Proxy = "inherit"
	cmd.Auto = true
	attack := cmd
	attack.Account = f.sponsor
	invoke(attack, false, false)
	attack = cmd
	attack.Template = "tpl"
	invoke(attack, false, false)
	attack = cmd
	attack.Managed = &selfManaged{Up: 3}
	invoke(attack, false, false)
	attack = cmd
	attack.TargetHost = "127.0.0.1"
	invoke(attack, false, false)
	result := invoke(cmd, false, true).(map[string]any)
	if result["status"] != "preview" || result["port"] != 21000 {
		t.Fatal(result)
	}
	prior, _ := selfCurrent(t, f)
	if len(prior.Catalog.Services) != 0 {
		t.Fatal("preview modified catalog")
	}
	id := invoke(cmd, true, true).(map[string]string)["id"]
	productAck(t, f)
	if invoke(cmd, true, true).(map[string]string)["id"] != id {
		t.Fatal("replay duplicate")
	}
	pending := selfCommandAt(t, f, "update")
	cmd.Revision, cmd.Version = pending.Revision, pending.Version
	cmd.Action, cmd.ID, cmd.Key = "update", id, identity.Random()
	cmd.Proxy = "v2"
	invoke(cmd, false, true)
	g := testCustomerGrant()
	g.AllowProxy = false
	rule := selfCommandAt(t, f, "grant")
	rule.Grant = &g
	inventoryPost(t, f.admin, "/selfservice", rule, 200)
	productAck(t, f)
	invoke(cmd, true, false)
	now := selfCommandAt(t, f, "update")
	cmd.Version, cmd.Revision = now.Version, now.Revision
	for _, proxy := range []string{"off", "v1", "v2", "invalid"} {
		cmd.Proxy = proxy
		invoke(cmd, false, false)
		invoke(cmd, true, false)
	}
	cmd.Proxy = "inherit"
	cmd.TargetPort = 8443
	invoke(cmd, false, true)
	cmd.Action = "copy"
	invoke(cmd, false, true)
	cmd.Managed = &selfManaged{Down: 2}
	invoke(cmd, false, false)
	for _, action := range []string{"grant", "revoke", "disable", "stop_all", "delete_all", "batch", "reset", "meter_offer"} {
		q := selfCommandAt(t, f, action)
		invoke(q, false, false)
	}
}
