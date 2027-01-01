package node

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestIXMeasurementPortLease(t *testing.T) {
	t.Setenv("HOPAXIS_OBSERVE_PORT", "auto")
	var n Node
	n.o.ID = "ix"
	n.features = []string{spec.PathProbeFeature}
	l := spec.Listener{ID: "dst", NodeID: "ix", Role: "transit", Allow: []string{"192.0.2.1/32"}, Bind: "0.0.0.0", Port: 20001}
	n.applied.Listeners = []spec.Listener{l}
	lease := ixPortLease{network: "udp4", bind: l.Bind, port: 20002, until: time.Now().Add(time.Minute)}
	n.keepIXPort("ticket", lease, []string{"192.0.2.1", "192.0.2.1", "192.0.2.1"})
	cmd := spec.ProbeCommand{IXLease: "ticket", Peer: "192.0.2.1", Port: 20002, Kind: spec.DatagramKind, ListenerID: "dst", Receive: true, Datagram: &spec.DatagramBinding{}}
	if !n.useIXPort(cmd) {
		t.Fatal("fresh port not available")
	}
	for _, change := range []func(*spec.ProbeCommand){
		func(c *spec.ProbeCommand) { c.Peer = "192.0.2.2" },
		func(c *spec.ProbeCommand) { c.Port++ },
		func(c *spec.ProbeCommand) { c.ListenerID = "other" },
		func(c *spec.ProbeCommand) { c.Receive = false },
		func(c *spec.ProbeCommand) { c.Kind = "tcp-rate" },
		func(c *spec.ProbeCommand) { c.IXLease = "other" },
	} {
		c := cmd
		change(&c)
		if n.useIXPort(c) {
			t.Fatal("invalid lease accepted")
		}
	}
	n.applied.Listeners = append(n.applied.Listeners, spec.Listener{Port: cmd.Port})
	if n.useIXPort(cmd) {
		t.Fatal("occupied listener")
	}
	n.applied.Listeners = n.applied.Listeners[:1]
	t.Setenv("HOPAXIS_OBSERVE_PORT", "21004")
	if n.useIXPort(cmd) {
		t.Fatal("fixed port overridden")
	}
	t.Setenv("HOPAXIS_OBSERVE_PORT", "0")
	if n.useIXPort(cmd) {
		t.Fatal("local opt-out overridden")
	}
	t.Setenv("HOPAXIS_OBSERVE_PORT", "auto")
	n.features = nil
	if n.useIXPort(cmd) {
		t.Fatal("missing negotiation")
	}
	n.features = []string{spec.PathProbeFeature}
	lease.until = time.Now().Add(-time.Second)
	n.ixPorts[cmd.IXLease] = lease
	if n.useIXPort(cmd) {
		t.Fatal("expired lease")
	}
	cmd.VerifiedPort = true
	raw, _ := json.Marshal(cmd)
	if strings.Contains(strings.ToLower(string(raw)), "verified") {
		t.Fatal("local flag disclosed")
	}
	var forged spec.ProbeCommand
	if e := json.Unmarshal([]byte(`{"VerifiedPort":true,"verified_port":true}`), &forged); e != nil || forged.VerifiedPort {
		t.Fatal("unsafe wire flag")
	}
}
