package node

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

func TestLocalUpdateCompatibility(t *testing.T) {
	for _, l := range []spec.Listener{
		{NodeLimits: &spec.NodeLimits{BlockSOCKS: true}}, {Shared: []spec.SharedBinding{{ID: "opaque"}}},
		{SelfTargets: &spec.SelfDialPolicy{Public: true}}, {WGVersion: 3}, {Stream: &spec.StreamLink{}},
		{Driver: "fxp-v2udp", FXP: &spec.FXPLink{Routed: true}}, {Strategy: "chain-backup-ip_hash"}, {WireGuard: "custom", Strategy: "reverse-accept"},
	} {
		n := Node{applied: spec.Assignment{Listeners: []spec.Listener{l}}}
		for _, version := range []string{"v2.2.0", "v2.1.9", ""} {
			if err := n.allowUpdate(version, spec.Reply{}); err == nil {
				t.Fatal("unprotected listener", l, version)
			}
		}
		if err := n.allowUpdate("v2.2.1", spec.Reply{}); err != nil {
			t.Fatal(err)
		}
	}
	n := Node{applied: spec.Assignment{Listeners: []spec.Listener{{Driver: "native", Limits: &spec.ServiceLimits{MaxIPs: 3}}}}}
	if err := n.allowUpdate("v2.2.0", spec.Reply{}); err != nil {
		t.Fatal("existing limits blocked", err)
	}
	for _, reply := range []spec.Reply{
		{AccountLimits: []spec.AccountLimit{{MaxConnections: 5}}}, {EntryGate: &spec.EntryGate{Stop: []string{"front"}}},
		{SharedLeases: []spec.SharedLease{{}}}, {Ingress: &spec.IngressCommand{}}, {ManagedWG: &spec.ManagedWGCommand{}}, {Power: &spec.PowerChallenge{}},
	} {
		if err := n.allowUpdate("v2.2.0", reply); err == nil {
			t.Fatal("accepted current exchange", reply)
		}
	}
	n.managedWG.states = map[string]wgLocal{"k": {Epoch: 5}}
	if err := n.allowUpdate("v2.2.0", spec.Reply{}); err != nil {
		t.Fatal("revoked peer", err)
	}
	n.managedWG.states["k"] = wgLocal{Key: "local-only"}
	if err := n.allowUpdate("v2.2.0", spec.Reply{}); err == nil {
		t.Fatal("pending peer")
	}
}

func TestLocalUpdatePolicyReaders(t *testing.T) {
	for _, l := range []spec.Listener{
		{Driver: "fxp-v1", FXP: &spec.FXPLink{Routed: true}}, {Driver: "fxp-v3", FXP: &spec.FXPLink{Routed: true}},
		{Driver: "native", Limits: &spec.ServiceLimits{ProductRate: spec.ProductRate{RateMode: "shared"}}},
		{Driver: "socat", Protocol: "both"}, {Driver: "nginx", TargetFamily: "ipv6"},
	} {
		n := Node{applied: spec.Assignment{Listeners: []spec.Listener{l}}}
		for _, old := range []string{"", "v2.2.1", "v2.3.0"} {
			if err := n.allowUpdate(old, spec.Reply{}); err == nil {
				t.Fatal("allowed unsupported reader", l.Driver, old)
			}
		}
		if err := n.allowUpdate("v2.4.0", spec.Reply{}); err != nil {
			t.Fatal(err)
		}
	}
	n := Node{}
	reply := spec.Reply{AccountLimits: []spec.AccountLimit{{AccountThresholds: spec.AccountThresholds{Expires: 90}}}}
	if n.allowUpdate("v2.3.0", reply) == nil {
		t.Fatal("ignored incoming account expiration")
	}
	n.accountLimits = reply.AccountLimits
	if n.allowUpdate("v2.3.0", spec.Reply{}) == nil {
		t.Fatal("ignored local account expiration")
	}
}

func TestLocalUpdateNativeAndDockerFence(t *testing.T) {
	dir := t.TempDir()
	db, err := persist.Open(dir, "node", nodeSchema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	n := Node{o: Options{ID: "a", Version: "v2.2.1", Updates: true}, db: db, accountLimits: []spec.AccountLimit{{MaxIPs: 3}}}
	n.o.Driver.DataDir = dir
	task := spec.Maintenance{Node: "a", ID: "native_block_01", Action: "rollback", Version: "v2.2.0", Expires: time.Now().Add(time.Minute)}
	err = n.maintain(t.Context(), spec.Reply{Maintenance: &task})
	if err != nil {
		t.Fatal(err)
	}
	var rec spec.MaintenanceReceipt
	if err = persist.Load(db, "maint.receipt", &rec); err != nil || rec.ID != task.ID || !strings.Contains(rec.Error, "账户") {
		t.Fatal(rec, err)
	}
	if _, err = os.Stat(filepath.Join(dir, "update-backups")); !os.IsNotExist(err) {
		t.Fatal("backup before refusal")
	}
	n.o.Updates = false
	n.o.UpdateBridge = t.TempDir()
	task.ID = "docker_block_01"
	task.Version = ""
	h := updatecenter.Status{Role: updatecenter.Node, Mode: updatecenter.Docker, Previous: "v2.2.0", Version: n.o.Version, Phase: updatecenter.Idle, Generation: "generation", Updated: time.Now()}
	writeStatus := func() {
		t.Helper()
		raw, e := json.Marshal(h)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(n.o.UpdateBridge, "status.json"), raw, 0600); e != nil {
			t.Fatal(e)
		}
	}
	writeStatus()
	if err = n.maintain(t.Context(), spec.Reply{Maintenance: &task}); err != nil {
		t.Fatal(err)
	}
	if err = persist.Load(db, "maint.receipt", &rec); err != nil || rec.ID != task.ID || !strings.Contains(rec.Error, "账户") {
		t.Fatal(rec, err)
	}
	request := filepath.Join(n.o.UpdateBridge, "request.json")
	if _, err = os.Stat(request); !os.IsNotExist(err) {
		t.Fatal("unsafe request written")
	}
	n.accountLimits = nil
	task.ID = "docker_block_02"
	if err = n.maintain(t.Context(), spec.Reply{Maintenance: &task}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(request)
	if err != nil || json.Unmarshal(raw, &h.Task) != nil || h.Task.Target != "v2.2.0" {
		t.Fatal("compatible request not written", err)
	}
	h.Phase = updatecenter.Prepare
	h.Challenge = "startup-proof"
	writeStatus()
	n.dockerHealth(t.Context(), spec.Reply{Maintenance: &task, EntryGate: &spec.EntryGate{Quota: []string{"front"}}})
	proof, err := os.ReadFile(filepath.Join(n.o.UpdateBridge, "proof.json"))
	var p struct{ Error, Backup string }
	if err != nil || json.Unmarshal(proof, &p) != nil || p.Error == "" || p.Backup != "" {
		t.Fatal("Docker ignored late gate", err)
	}
}

func TestDockerUpdateWaitsForAuthoritativeReceipt(t *testing.T) {
	var n Node
	n.o.Version = "v2.6.3"
	n.o.UpdateBridge = t.TempDir()
	task := spec.Maintenance{ID: "docker_update_01", Action: "upgrade", Version: "v2.6.3"}
	var r spec.MaintenanceReceipt
	check := func(complete bool, detail string) {
		t.Helper()
		r = spec.MaintenanceReceipt{ID: task.ID, Version: n.o.Version}
		if got := n.dockerUpdate(&task, &r); got != complete || r.Error != detail {
			t.Fatalf("completion=%v receipt=%+v expected %v %q", got, r, complete, detail)
		}
	}
	check(false, "")
	// A stale or invalid status must not cause a request or a positive ack.
	file := filepath.Join(n.o.UpdateBridge, "status.json")
	state := updatecenter.Status{Role: updatecenter.Node, Mode: updatecenter.Docker, Version: n.o.Version, Phase: updatecenter.Idle, Generation: "valid_generation", Updated: time.Now().Add(-time.Minute)}
	state.History = []updatecenter.Record{{ID: task.ID, Status: "succeeded", Target: n.o.Version}}
	publish := func() {
		t.Helper()
		v, err := json.Marshal(state)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(file, v, 0600); err != nil {
			t.Fatal(err)
		}
	}
	publish()
	check(false, "")
	if _, err := os.Stat(filepath.Join(n.o.UpdateBridge, "request.json")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	state.Updated = time.Now()
	publish()
	check(true, "")
	if n.dockerWait.task != "" {
		t.Fatal("outage did not reset")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	task.ID = "docker_update_02"
	check(false, "")
	n.dockerWait.since = time.Now().Add(-time.Minute)
	check(true, "本机 Docker 更新程序未连接")
	task.ID = "docker_update_03"
	check(false, "")
	state.History = []updatecenter.Record{{ID: task.ID, Status: "failed", Detail: "请核对 .env"}}
	publish()
	check(true, "请核对 .env")
}

func TestChannelRollbackCompatibility(t *testing.T) {
	n := &Node{channel: channelSettings{Mode: "auto"}}
	if e := n.allowUpdate("v2.6.3", spec.Reply{}); e != nil {
		t.Fatal("direct path", e)
	}
	n.viaWSS.Store(true)
	if e := n.allowUpdate("v2.6.3", spec.Reply{}); e == nil {
		t.Fatal("incompatible WSS rollback")
	}
	if e := n.allowUpdate("v2.7.0", spec.Reply{}); e != nil {
		t.Fatal(e)
	}
	n.channel.Mode = "wss"
	n.viaWSS.Store(false)
	if e := n.allowUpdate("v2.6.3", spec.Reply{}); e == nil {
		t.Fatal("forced mode downgrade")
	}
}
