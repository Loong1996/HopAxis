package node

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/hostnet"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/nodegrant"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestNetworkApprovalNeedsAppliedReceipt(t *testing.T) {
	db, e := persist.Open(t.TempDir(), "host", "")
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	_, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	peer, inst := strings.Repeat("1", 64), spec.FirewallFeature+strings.Repeat("a", 32)
	now := time.Now()
	approve := func(gen int64) *spec.HostPermit {
		p, e := hostnet.Issue(key, "office", inst, peer, gen, nil, nil, now)
		if e != nil {
			t.Fatal(e)
		}
		return p
	}
	first, second := approve(1), approve(2)
	h := &networkHost{db: db, instance: inst, binding: bbrHostBinding{Node: "office", Pin: identity.Hash(string(first.Public))},
		firewall: driver.NewHostFirewall(driver.Options{}, nil)}
	h.state = approvedNetwork{Instance: inst, Current: approvalID(first), Pending: approvalID(second)}
	q := networkRequest{Operation: "apply", Permit: second}
	if _, ok := h.verified(q, now.Add(time.Hour)); !ok {
		t.Fatal("pending offline restore")
	}
	if _, ok := h.verified(networkRequest{Operation: "apply", Permit: approve(3)}, now.Add(time.Hour)); ok {
		t.Fatal("expired new grant")
	}
	now = now.Add(time.Second) // fresh expiry for the same generation
	if _, ok := h.verified(networkRequest{Operation: "apply", Permit: approve(1)}, now); ok {
		t.Fatal("different grant for saved generation")
	}
	confirm := func(p *spec.HostPermit) bool {
		return h.handle(context.Background(), networkRequest{Operation: "confirm", Permit: p}, peer, 0).Error == ""
	}
	if !h.handle(context.Background(), networkRequest{Operation: "health"}, peer, 0).Detached {
		t.Fatal("ingress-only session cannot claim healthy NAT")
	}
	if confirm(nil) || confirm(second) {
		t.Fatal("unapplied assignment confirmed")
	}
	h.applied = approvalID(second)
	if confirm(first) || !confirm(second) || confirm(second) || h.state.Current != h.applied || h.state.Pending.Key != "" {
		t.Fatal("invalid receipt accepted")
	}
	if _, ok := h.verified(networkRequest{Operation: "apply", Permit: first}, now); ok {
		t.Fatal("prior generation replayed")
	}
	third := approve(3)
	h.applied = approvalID(third)
	h.state.Pending = h.applied
	if h.handle(context.Background(), networkRequest{Operation: "discard", Permit: third}, peer, 0).Error != "" || h.state.Pending.Key != "" || h.state.Current != approvalID(second) || confirm(third) {
		t.Fatal("first write rollback")
	}
}

func TestNetworkFramesAndLocalScope(t *testing.T) {
	var frame bytes.Buffer
	var request networkRequest
	if sendNetwork(&frame, networkRequest{Operation: "sample"}) != nil || readNetwork(&frame, &request, 128) != nil || request.Operation != "sample" {
		t.Fatal("frame")
	}
	for _, data := range []string{"", "{}{}", "{}garbage", "{\"extra\":true}", strings.Repeat(" ", 500)} {
		frame.Reset()
		binary.Write(&frame, binary.BigEndian, uint32(len(data)))
		frame.WriteString(data)
		if readNetwork(&frame, &request, 128) == nil {
			t.Fatalf("unexpected frame %q", data)
		}
	}
	const env = "HOPAXIS_INGRESS_PORTS"
	t.Setenv(env, "")
	if _, err := localIngressScope(); err == nil {
		t.Fatal("blank must not authorize active listeners")
	}
	os.Unsetenv(env)
	scope, err := localIngressScope()
	if err != nil || scope != nil {
		t.Fatal(scope, err)
	}
	protected := hostProtected("https://[2001:db8::1]:25000")
	p := spec.IngressPolicy{Rules: []spec.IngressRule{{Protocol: "tcp", Port: 31000, Mode: "block"}}}
	if withinIngress(scope, protected, p) != nil {
		t.Fatal("approved tuple rejected")
	}
	for _, port := range []int{22, 2222, 9800, 9810, 25000, 65536} {
		p.Rules[0].Port = port
		if withinIngress(scope, protected, p) == nil {
			t.Fatalf("protected %d", port)
		}
	}
	t.Setenv(env, "tcp/31000")
	scope, err = localIngressScope()
	p.Rules[0].Port = 31000
	if err != nil || withinIngress(scope, protected, p) != nil {
		t.Fatal(err)
	}
	p.Rules[0].Protocol = "udp"
	if withinIngress(scope, protected, p) == nil {
		t.Fatal("expanded port authorization")
	}
}

func TestNodeDisplayFlags(t *testing.T) {
	for _, name := range []string{nodegrant.Support, nodegrant.Stream, nodegrant.ManagedWG, nodegrant.ForwardxWG, nodegrant.Mimic, nodegrant.Ingress, nodegrant.BBR, nodegrant.BBRPersist} {
		t.Setenv(name, "1")
	}
	n := Node{o: Options{UpdateAllowed: true, AllowKernels: true, AllowManagementRelays: true, Driver: driver.Options{EnableIPTables: true, EnableNFT: true}}}
	if n.localPermissions() != spec.NodePermissions+strings.Repeat("1", 15) {
		t.Fatal(n.localPermissions())
	}
	n.o.KernelActions = "upgrade"
	t.Setenv(nodegrant.BBR, "0")
	t.Setenv(nodegrant.Support, "")
	n.o.Driver.EnableIPTables = false
	if n.localPermissions() != spec.NodePermissions+"011111110000101" {
		t.Fatal(n.localPermissions())
	}
}
