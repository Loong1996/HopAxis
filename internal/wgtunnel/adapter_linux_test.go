package wgtunnel

import (
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExternalBindPins(t *testing.T) {
	t.Setenv("HOPAXIS_ALLOW_FORWARDXWG", "")
	t.Setenv("HOPAXIS_ALLOW_MIMIC", "")
	if FXWGStatus() != "disabled" || MimicStatus() != "disabled" {
		t.Fatal("adapter unexpectedly enabled")
	}
	raw := []byte("#!/bin/sh\nprintf '%s\\n' bad-version\n")
	path := filepath.Join(t.TempDir(), "qa")
	if e := os.WriteFile(path, raw, 0700); e != nil {
		t.Fatal(e)
	}
	h := sha256.Sum256(raw)
	pin := hex.EncodeToString(h[:])
	if f, e := pinned(path, pin); e != nil {
		t.Fatal(e)
	} else {
		f.Close()
	}
	t.Setenv("HOPAXIS_ALLOW_FORWARDXWG", "1")
	t.Setenv("HOPAXIS_FORWARDXWG", path)
	t.Setenv("HOPAXIS_FORWARDXWG_SHA256", pin)
	if FXWGStatus() != "version" {
		t.Fatal("incorrect protocol version")
	}
	if f, e := pinned(path, strings.Repeat("a", 64)); e == nil {
		f.Close()
		t.Fatal("wrong pin")
	}
	if e := os.Symlink(path, path+"-link"); e != nil {
		t.Fatal(e)
	}
	if f, e := pinned(path+"-link", pin); e == nil {
		f.Close()
		t.Fatal("symlink accepted")
	}
	t.Setenv("HOPAXIS_ALLOW_MIMIC", "1")
	t.Setenv("HOPAXIS_MIMIC", path)
	if MimicStatus() != "binary" {
		t.Fatal("incorrect or missing official build accepted")
	}
	p := mimicPermit{device: "qa0", local: netip.MustParseAddrPort("[fd00::1]:24501")}
	if strings.Join(p.args(true), " ") != "run --quiet --filter=local=[fd00::1]:24501 --check qa0" {
		t.Fatal("unbounded arguments")
	}
	if e := new(mimicBind).Send(nil, nil); e == nil {
		t.Fatal("unavailable component leaked via direct path")
	}
	for _, value := range []string{"*", "-x", "eth 0", "lo", "outside/../eth1"} {
		t.Setenv("HOPAXIS_MIMIC_INTERFACE", value)
		t.Setenv("HOPAXIS_MIMIC_NETWORK", "office")
		t.Setenv("HOPAXIS_MIMIC_LOCAL", "192.0.2.1:24100")
		if _, e := loadMimicPermit(); e == nil {
			t.Fatal("unapproved interface")
		}
	}
}
func TestMimicRuntimePreflight(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_MIMIC_DEBIAN") != "1" {
		t.Skip("disposable ARM64 guest without module only")
	}
	if os.Geteuid() == 0 {
		t.Fatal("run preflight as a normal account")
	}
	if _, e := os.Stat("/sys/module/mimic"); !os.IsNotExist(e) {
		t.Fatal("expected no module")
	}
	f, err := mimicFile()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if programVersion(f) != "0.7.1" || MimicStatus() != "module" {
		t.Fatal("expected verified program, missing module")
	}
	p := Profile{Name: "test", ListenPort: 24100, Transport: "mimic", MTU: 1280}
	b, e := newMimicBind(p)
	if e != nil {
		t.Fatal(e)
	}
	if _, _, err := b.Open(p.ListenPort); err == nil {
		b.Close()
		t.Fatal("started without prerequisites")
	}
	if _, e := os.Stat("/sys/module/mimic"); !os.IsNotExist(e) {
		t.Fatal("module changed")
	}
	t.Log("Mimic 0.7.1 official runtime confirmed, no module, no automatic installation and no fallback")
}
