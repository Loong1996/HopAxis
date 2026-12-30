//go:build unix

package node

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/hostguard"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestLocalRecoveryNodeSocketReceiptAndRestart(t *testing.T) {
	dir, e := os.MkdirTemp("", "g")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Chdir(dir)
	n := meterNode(t, t.TempDir())
	n.o.Fingerprint = identity.Hash("controller")
	path := filepath.Join(dir, "permit.json")
	t.Setenv("HOPAXIS_LOCAL_RECOVERY", path)
	key := identity.Hash("node a secret")
	consent := localRecovery{hostConsent: hostConsent{Version: 1, Controller: n.o.Fingerprint, Node: "a", Expires: time.Now().UTC().Add(time.Hour)}, Target: "ix", Instance: "vm-1", Previous: "45.244.170.1", Key: key}
	raw, _ := json.Marshal(consent)
	if e = os.WriteFile(path, raw, 0600); e != nil {
		t.Fatal(e)
	}
	socket, e := net.Listen("unix", "replace-public-ip.sock")
	if e != nil {
		t.Fatal(e)
	}
	var calls, results atomic.Int32
	claim := hostguard.Claim{Node: "ix", Executor: "a", Permit: identity.Hash(string(raw)), Expires: time.Now().Unix() + 25, Order: &hostguard.Order{Operation: "replace_public_ip", Previous: consent.Previous, Instance: consent.Instance, RequestID: identity.Random()}}
	adapter := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var order hostguard.Order
		if json.NewDecoder(r.Body).Decode(&order) != nil || order != *claim.Order || r.Method != "POST" || r.Host != "localhost" || r.URL.Path != "/v1/replace-public-ip" || r.Header.Get("Authorization") != "Bearer "+key || r.Header.Get("Idempotency-Key") != order.RequestID {
			t.Error("unscoped adapter call")
		}
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(hostguard.Answer{RequestID: order.RequestID, State: "changed", Address: "45.244.170.2", Charged: true})
	})}
	go adapter.Serve(socket)
	defer adapter.Close()
	controller := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q hostguard.Poll
		if json.NewDecoder(r.Body).Decode(&q) != nil || q.Node != "ix" || q.Permit != claim.Permit || r.URL.Path != "/api/v2/node/address-recovery" {
			t.Error("wrong poll")
		}
		if q.Result == nil {
			_ = json.NewEncoder(w).Encode(claim)
			return
		}
		if q.Result.State != "changed" || q.Result.RequestID != claim.Order.RequestID || !q.Result.Charged {
			t.Error("receipt lost")
		}
		if results.Add(1) == 1 {
			http.Error(w, "simulated outage", 503)
			return
		}
		_ = json.NewEncoder(w).Encode(hostguard.Claim{Received: q.Result.RequestID})
	}))
	defer controller.Close()
	n.client = controller.Client()
	n.o.Controller = controller.URL
	n.features = []string{spec.ExtendedCapabilities, "observe-v1"}
	var r spec.Report
	n.powerReport(&r, time.Now())
	if !slices.Contains(r.Status.Drivers, hostguard.Recovery) {
		t.Fatal("local adapter not advertised")
	}
	wrong := claim
	wrong.Executor = "other"
	if e = n.useRecovery(t.Context(), wrong); e != nil || calls.Load() != 0 {
		t.Fatal("cross-node execution")
	}
	n.powerReply(t.Context(), spec.Reply{}, time.Now())
	if calls.Load() != 1 {
		t.Fatal("adapter not called")
	}
	n.powerReply(t.Context(), spec.Reply{}, time.Now())
	ledger, e := n.recoveryLedger()
	if e != nil || ledger.Pending == nil || ledger.Pending.Result.State != "changed" {
		t.Fatal("missing receipt", e)
	}
	if strings.Contains(ledger.Pending.Permit, key) {
		t.Fatal("leaked credential")
	}
	n.power = nodePower{}
	n.powerReply(t.Context(), spec.Reply{}, time.Now())
	ledger, e = n.recoveryLedger()
	if e != nil || ledger.Pending != nil || results.Load() != 2 {
		t.Fatal("receipt retry failed")
	}
	replay := claim
	duplicate := *claim.Order
	duplicate.RequestID = identity.Random()
	replay.Order = &duplicate
	if e = n.useRecovery(t.Context(), replay); e != nil || calls.Load() != 1 {
		t.Fatal("replayed spent grant")
	}
	if e = os.Chmod(path, 0644); e != nil {
		t.Fatal(e)
	}
	if _, ok := n.localRecovery(time.Now()); ok {
		t.Fatal("accepted public file")
	}
}

func TestSourceHostLocalGrant(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "kernel.json")
	t.Setenv("HOPAXIS_CONNTRACK_FILE", path)
	n := Node{o: Options{ID: "a", Fingerprint: identity.Hash("controller")}}
	n.applied.Listeners = []spec.Listener{{ID: "x", ServiceID: "local", NodeID: "a", Driver: "iptables", Role: "entry", Bind: "10.0.0.2", Port: 2345, Protocol: "both", Target: "10.0.0.5:443"}}
	now := time.Now()
	if _, k, _ := n.permittedSources(now); k != "" {
		t.Fatal("missing consent")
	}
	raw := `{"version":1,"controller_fingerprint":"` + n.o.Fingerprint + `","node":"a","expires":"` + now.UTC().Add(time.Hour).Format(time.RFC3339) + `","entries":[{"service":"local","bind":"10.0.0.2","port":2345,"protocol":"both","target":"10.0.0.5:443"}]}`
	if e := os.WriteFile(path, []byte(raw), 0600); e != nil {
		t.Fatal(e)
	}
	if l, k, _ := n.permittedSources(now); len(l) != 1 || k == "" {
		t.Fatal("failed valid permit")
	}
	if _, k, _ := n.permittedSources(now.Add(time.Hour)); k != "" {
		t.Fatal("expired permit")
	}
	n.applied.Listeners[0].Target = "10.0.0.6:443"
	if _, k, _ := n.permittedSources(now); k != "" {
		t.Fatal("stale target")
	}
}

type rejectingPower struct{ fakePower }

func (a *rejectingPower) powerOff(context.Context, spec.PowerChallenge) error {
	a.calls++
	return errors.New("simulated adapter rejection")
}

func TestLocalPowerFailureAndRestart(t *testing.T) {
	n := meterNode(t, t.TempDir())
	now := time.Date(2028, 2, 8, 12, 0, 0, 0, time.UTC)
	x := &rejectingPower{}
	x.grant = spec.PowerReport{State: "eligible", Boot: identity.Hash("boot"), Permit: identity.Hash("permit"), Interface: "wan", Minimum: 800}
	n.features = []string{spec.PowerFeature}
	n.power.adapter = x
	n.meter.when = now
	ch := spec.PowerChallenge{ID: identity.Random(), Node: "a", Interface: "wan", Boot: x.grant.Boot, Permit: x.grant.Permit, Period: "2028-02-01", Reset: "2028-03-01", Threshold: 900, Reading: 1000, Expires: now.Unix() + 20}
	run := func() {
		for _, v := range []bool{false, true} {
			ch.Execute = v
			if e := n.powerReply(t.Context(), spec.Reply{Power: &ch}, now); e != nil {
				t.Fatal(e)
			}
		}
	}
	run()
	n.power = nodePower{adapter: x}
	if err := persist.Load(n.db, spec.PowerFeature, &n.power.last); err != nil {
		t.Fatal(err)
	}
	ch.ID = identity.Random()
	run()
	var r spec.Report
	n.powerReport(&r, now)
	if x.calls != 1 || r.Power.Outcome != "failed" || r.Power.Receipt == ch.ID {
		t.Fatal("lost failure or repeated power attempt")
	}
}
