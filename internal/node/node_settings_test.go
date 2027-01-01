package node

import (
	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"testing"
	"time"
)

func TestNodeSettingsActivation(t *testing.T) {
	for _, key := range []string{"PATH", "HOPAXIS_WG_FILE", "HOPAXIS_FXP", "HOPAXIS_NGINX", "HOPAXIS_SOCAT"} {
		t.Setenv(key, "")
	}
	t.Setenv("HOPAXIS_OBSERVE_PORT", "auto")
	base := t.TempDir()
	db, e := persist.Open(base, "node", nodeSchema)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	m, e := driver.New(driver.Options{DataDir: base})
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	n := Node{db: db, driver: m, o: Options{ID: "a", Controller: "https://example.org:9800"}}
	if e = n.loadNodeSettings(); e != nil {
		t.Fatal(e)
	}
	var report spec.Report
	n.settingsReport(&report)
	if report.Settings != nil {
		t.Fatal("sent unnegotiated receipt")
	}
	n.features = []string{spec.NodeSettingsFeature}
	p := 23456
	cmd := spec.NodeSettingsCommand{Node: "other", ID: "c1", Revision: 1, Value: spec.NodeSettings{ProbePort: &p, NoSources: true}}
	answer := spec.Reply{Settings: &cmd, Features: n.features}
	n.settingsReply(answer)
	if n.settings.Last.Revision != 0 {
		t.Fatal("wrong node accepted")
	}
	cmd.Node = "a"
	n.settingsReply(answer)
	if n.settings.Last.Code != "applied" || !n.settings.Active.NoSources || *n.settings.Active.ProbePort != p {
		t.Fatal(n.settings)
	}
	n.settingsReport(&report)
	if report.Settings == nil || report.Settings.ID != "c1" {
		t.Fatal("missing receipt")
	}
	n.settingsReply(spec.Reply{Features: n.features, SettingsAck: "c1"})
	report = spec.Report{}
	n.settingsReport(&report)
	if report.Settings != nil {
		t.Fatal("duplicate receipt after ack")
	}
	n.settings.lastSync = time.Now().Add(-6 * time.Minute)
	n.settingsReport(&report)
	if report.Settings == nil || report.Settings.ID != "c1" {
		t.Fatal("restored controller would miss the active revision")
	}
	n.managementRelay.routes = []spec.ManagementRelayRoute{{Listen: "127.0.0.1:28733", SSHAddress: "127.0.0.1:29733"}}
	if !n.reservedSettingPort(28733) || !n.reservedSettingPort(29733) {
		t.Fatal("management relay port not protected")
	}
	cmd.Value = spec.NodeSettings{}
	cmd.ID = "other"
	n.settingsReply(answer)
	if !n.settings.Active.NoSources {
		t.Fatal("replay")
	}
	t.Setenv("HOPAXIS_OBSERVE_PORT", "0")
	cmd.Revision++
	cmd.ID = "c2"
	cmd.Value = spec.NodeSettings{ProbePort: &p}
	n.settingsReply(answer)
	if n.settings.Last.Code != "local_port" || !n.settings.Active.NoSources {
		t.Fatal("local off ignored")
	}
	n.settings = nodeSettingsState{}
	if e = n.loadNodeSettings(); e != nil || n.settings.Last.Code != "local_port" || !n.settings.Active.NoSources {
		t.Fatal("lost receipt after restart", e)
	}
	cmd.Revision++
	cmd.ID = "c3"
	cmd.Value = spec.NodeSettings{}
	n.settingsReply(answer)
	if !n.settings.Active.Empty() || n.settings.Last.Code != "applied" {
		t.Fatal(n.settings)
	}
}
