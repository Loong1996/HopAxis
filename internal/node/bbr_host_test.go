package node

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPluginBBRDefaultGrants(t *testing.T) {
	const grant, persist = "HOPAXIS_ALLOW_BBR", "HOPAXIS_ALLOW_BBR_PERSIST"
	for _, key := range []string{grant, persist} {
		t.Setenv(key, "0")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	if !bbrEnabled(grant) || !bbrPersistAllowed() {
		t.Fatal("missing grants must default on")
	}
	for _, v := range []string{"", "false", "0", "yes", "1 "} {
		t.Setenv(persist, v)
		if !bbrEnabled(grant) || bbrPersistAllowed() {
			t.Fatal("persist opt out ignored", v)
		}
		t.Setenv(persist, "1")
		t.Setenv(grant, v)
		if bbrEnabled(grant) || bbrPersistAllowed() {
			t.Fatal("write opt out ignored", v)
		}
		t.Setenv(grant, "1")
	}
}

func TestPluginBBRHostInput(t *testing.T) {
	for _, raw := range []string{`{"command":{"path":"/tmp/never"}}`, `{}{}`, `{"shell":true}`, strings.Repeat(" ", maxBBRFrame) + "{}"} {
		if readBBRFrame(strings.NewReader(raw), &hostBBRRequest{}) == nil {
			t.Fatal("accepted malformed frame")
		}
	}
	pin := strings.Repeat("a", 64)
	cfg := "HOPAXIS_NODE_ID='edge-1'\nHOPAXIS_FINGERPRINT=" + pin + "\nHOPAXIS_NODE_NAME=\"$(ignored)\"\nHOPAXIS_ALLOW_BBR_PERSIST=0\n"
	b, err := parseBBRBinding(cfg)
	if err != nil || len(b) != 3 || b["HOPAXIS_NODE_ID"] != "edge-1" || b["HOPAXIS_ALLOW_BBR_PERSIST"] != "0" {
		t.Fatal(b, err)
	}
	for _, bad := range []string{cfg + "HOPAXIS_ALLOW_BBR_PERSIST=1", strings.Replace(cfg, "edge-1", "../escape", 1), strings.Replace(cfg, pin, pin[:16], 1)} {
		if _, err := parseBBRBinding(bad); err == nil {
			t.Fatal("ambiguous or invalid binding")
		}
	}
}

func TestPluginBBRHostSignedLifecycle(t *testing.T) {
	p, proc, cfg := tuningFixture(t)
	put := func(file, value string) {
		t.Helper()
		if err := proc.WriteFile(file, []byte(value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put(bbrAvailable, "cubic reno")
	put(bbrQdisc, "pfifo_fast")
	pub, signer, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	o := BBRHostOptions{ID: "a", Fingerprint: identity.Hash(string(der)), Mode: "docker"}
	dir := t.TempDir()
	n := bbrNode(t, dir)
	defer func() { n.db.Close() }()
	h, err := openBBRHost(o, n.db, p)
	if err != nil {
		t.Fatal(err)
	}
	instance := h.binding.Instance
	sign := func(c spec.PluginCommand) spec.PluginCommand {
		t.Helper()
		c.Node = "a"
		if c.Expires.IsZero() {
			c.Expires = time.Now().Add(time.Minute)
		}
		if err := plugins.SignBBRHost(&c, instance, signer); err != nil {
			t.Fatal(err)
		}
		return c
	}
	query := sign(tuningRead("inspect", nil))
	first := h.handle(hostBBRRequest{Command: &query}).Receipt
	if first == nil || first.Current == nil || first.BBR.State != "ready" || first.Current.Qdisc != "pfifo_fast" {
		t.Fatal(first)
	}
	target := bbrTarget
	target.Persist = true
	c := tuningWrite("on", spec.PluginApply, *first, target)
	c.Approval.KernelRequest = true
	if h.handle(hostBBRRequest{Command: &c}).Receipt != nil {
		t.Fatal("unsigned change")
	}
	c = sign(c)
	if denial := h.handle(hostBBRRequest{Command: &c, RuntimeOnly: true}).Receipt; denial == nil || denial.Error == "" {
		t.Fatal("persist bypassed opt out")
	}
	h.proc.requestBBR = func() error { return errors.New("unsupported") }
	refused := h.handle(hostBBRRequest{Command: &c}).Receipt
	if refused == nil || refused.Error == "" || p.read(bbrQdisc) != "pfifo_fast" || p.read(bbrAlgorithm) != "cubic" {
		t.Fatal(refused)
	}
	if _, err := cfg.Stat(bbrFilename); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected persistent write")
	}
	loaded := 0
	h.proc.requestBBR = func() error {
		loaded++
		put(bbrAvailable, "cubic reno bbr")
		return p.set(bbrAlgorithm, "bbr")
	}
	c.ID = "retry"
	c = sign(c)
	apply := h.handle(hostBBRRequest{Command: &c}).Receipt
	if apply == nil || apply.Error != "" || apply.Original == nil || p.read(bbrQdisc) != "fq" || p.read(bbrAlgorithm) != "bbr" {
		t.Fatal(apply)
	}
	if err := n.db.Close(); err != nil {
		t.Fatal(err)
	}
	n = bbrNode(t, dir)
	other := o
	other.ID = "new"
	if _, err = openBBRHost(other, n.db, p); err == nil {
		t.Fatal("active recovery lost its host binding")
	}
	h, err = openBBRHost(o, n.db, p)
	if err != nil || h.binding.Instance != instance {
		t.Fatal("restart", err)
	}
	restore := sign(tuningWrite("restore", spec.PluginRestore, *apply, *apply.Original))
	after := h.handle(hostBBRRequest{Command: &restore}).Receipt
	if after == nil || after.Error != "" || after.Original != nil || *after.Current != *first.Current {
		t.Fatal("restore", after)
	}
	if _, err = cfg.Stat(bbrFilename); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("file not removed")
	}
	if repeat := h.handle(hostBBRRequest{Command: &c}).Receipt; repeat == nil || repeat.Error != "" || loaded != 1 || p.read(bbrAlgorithm) != "cubic" || p.read(bbrQdisc) != "pfifo_fast" {
		t.Fatal("replayed mutation", repeat)
	}
}
