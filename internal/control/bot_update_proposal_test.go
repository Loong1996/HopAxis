package control

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestChatProposeControllerAndRollback(t *testing.T) {
	channel := "telegram"
	mode := botChannel{Operations: true, Updates: true}
	s, _, admin, _ := updateFixture(t)
	chatEnvironment(t, channel, false)
	p := chatPolicyOn(t, s, channel, mode)
	chatSend(t, s, channel, botTestUser, "/ops upgrade panel v2.3.0", "身份")
	chatSend(t, s, channel, botTestAdmin, "/ops upgrade panel https://invalid.test", "正式版本")
	chatSend(t, s, channel, botTestAdmin, "/ops upgrade panel v2.3.0", "尚未执行")
	records, e := botUpdateRecords(s.db)
	settlementCheck(t, e)
	if len(records) != 1 || records[0].Code != "" || records[0].Session != "" || records[0].Status != "proposed" {
		t.Fatal("proposal created authority")
	}
	if _, e = os.Stat(filepath.Join(s.options.UpdateBridge, "request.json")); !os.IsNotExist(e) {
		t.Fatal("proposal submitted before approval")
	}
	x := records[0]
	chatSend(t, s, channel, botTestAdmin, "/ops update "+x.ID, "未找到")
	payload := map[string]any{"channel": channel, "proposal": x.ID, "password": "testing-credential-2026", "confirm": true, "policy": p.Version, "current": x.Current, "target": "v2.3.1", "revision": x.Revision}
	admin.call(t, "POST /bots/update", accessJSON(payload), 409)
	payload["target"] = x.Target
	admin.call(t, "POST /bots/update", accessJSON(payload), 409)
	payload["ticket"] = previewUpgrade(t, admin).Ticket
	raw, _ := admin.call(t, "POST /bots/update", accessJSON(payload), 200)
	command := accessRead[map[string]any](t, raw)["command"].(string)
	chatSend(t, s, channel, botTestAdmin, command, "已确认")
	chatSend(t, s, channel, botTestAdmin, command, "未找到")
	f := newSettlementSite(t)
	admin = testConsole(t, f.Server).login(t)
	chatPolicyOn(t, f.Server, channel, mode)
	st := spec.NodeStatus{ID: "a", Drivers: []string{"native", "maint-v1", "updates-v1"}, Version: "v2.2.0", Update: &spec.UpdateState{Previous: "v2.1.0"}}
	_, e = f.exchange(f.peers["a"], spec.Report{Status: st})
	settlementCheck(t, e)
	chatSend(t, f.Server, channel, botTestAdmin, "/ops rollback a", "尚未执行")
	records, e = botUpdateRecords(f.db)
	settlementCheck(t, e)
	x = records[0]
	payload = map[string]any{"channel": channel, "proposal": x.ID, "password": "testing-credential-2026", "confirm": true, "policy": x.Policy, "current": x.Current, "target": x.Target, "revision": x.Revision, "node": x.Node}
	raw, _ = admin.call(t, "POST /bots/update", accessJSON(payload), 200)
	command = accessRead[map[string]any](t, raw)["command"].(string)
	if !strings.HasPrefix(command, "/ops update ") {
		t.Fatal("wrong confirmation")
	}
	chatSend(t, f.Server, channel, botTestAdmin, command, "已确认")
	reply, e := f.exchange(f.peers["a"], spec.Report{Status: st})
	settlementCheck(t, e)
	if reply.Maintenance == nil || reply.Maintenance.Action != "rollback" || reply.Maintenance.Version != "v2.1.0" {
		t.Fatal("unexpected maintenance")
	}
}
