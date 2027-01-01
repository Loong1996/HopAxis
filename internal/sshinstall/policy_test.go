package sshinstall

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"golang.org/x/crypto/ssh"
)

func fixturePin(b string) string {
	return "SHA256:" + base64.RawStdEncoding.EncodeToString([]byte(strings.Repeat(b, 32)))
}

func TestSSHTargetAuthorization(t *testing.T) {
	target := Grant{ID: "edge", Node: "entry-a", Host: "ix.test", Port: 2222, User: "operator", Jump: "gateway",
		Fingerprint: fixturePin("b"), KernelActions: "install,upgrade", RelaySetup: true}
	jump := Grant{ID: "gateway", JumpOnly: true, User: "transit", Host: "192.0.2.10", Port: 22, Fingerprint: fixturePin("a")}
	ok := Policy{Parallel: 2, Hosts: []Grant{target, jump}}
	raw, _ := json.Marshal(ok)
	dir := t.TempDir()
	file := filepath.Join(dir, "authorized.json")
	write := func(b []byte) {
		t.Helper()
		if err := os.WriteFile(file, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(raw)
	if got, e := ReadPolicy(file); e != nil || !reflect.DeepEqual(got, ok) {
		t.Fatal(e)
	}
	if !target.Allows("upgrade", false) || target.Allows("remove", false) || target.Allows("install", true) ||
		jump.Allows("", false) {
		t.Fatal("grants were widened")
	}
	for _, change := range []func(*Grant){
		func(g *Grant) { g.Host = "ix.test/a" }, func(g *Grant) { g.User = "-root" }, func(g *Grant) { g.Port = 0 },
		func(g *Grant) { g.Host = "0.0.0.0" }, func(g *Grant) { g.Host = "192.0.2.400" }, func(g *Grant) { g.Host = "host\n" },
		func(g *Grant) { g.ID = jump.ID }, func(g *Grant) { g.Jump = g.ID }, func(g *Grant) { g.Jump = "unknown" },
		func(g *Grant) { g.HostKey = "ssh-dss" }, func(g *Grant) { g.Fingerprint = jump.Fingerprint },
		func(g *Grant) { g.Fingerprint = "" }, func(g *Grant) { g.KernelActions = "install,install" },
		func(g *Grant) { g.KernelActions = "unrecognized" }, func(g *Grant) { g.JumpOnly = true },
	} {
		g := target
		change(&g)
		invalid := Policy{Hosts: []Grant{g, jump}}
		if invalid.validate() == nil {
			t.Fatal("invalid target accepted", g.ID)
		}
	}
	for _, bad := range []string{`{}`, `{"hosts":null}`, `{"hosts":[],"parallel":5}`, `{"hosts":[],"secret":"not-an-option"}`, string(raw) + `{}`} {
		write([]byte(bad))
		if _, e := ReadPolicy(file); e == nil || strings.Contains(e.Error(), "not-an-option") {
			t.Fatal("invalid policy accepted or echoed input")
		}
	}
	write(raw)
	if e := os.Symlink(file, file+".link"); e == nil {
		if _, e = ReadPolicy(file + ".link"); e == nil {
			t.Fatal("symlink followed")
		}
	}
	if err := os.Chmod(file, 0660); err != nil {
		t.Fatal(err)
	}
	if _, e := ReadPolicy(file); e == nil {
		t.Fatal("writable file should not authorize a connection")
	}
	if _, err := Connect(context.Background(), ok, "gateway", Credentials{}); err != errPolicy {
		t.Fatal("jump-only profile could be used as a deployment target")
	}
}
func TestSSHInstallArguments(t *testing.T) {
	for _, origin := range []string{"http://controller.test", "https://host:0", "https://host:65536", "https://host/",
		"https://name:secret@host", "https://localhost:9810", "https://[::1]", "https://127.1.2.3",
		"https://[::ffff:127.0.0.1]", "https://[example.test]:22", "https://host?key=bad", "https://host#x",
		"https://a.invalid/action", "https://1.2.3.999", "https://0.0.0.0:1", "https://name.'"} {
		if ValidOrigin(origin, false) {
			t.Errorf("accepted invalid origin %q", origin)
		}
	}
	if !ValidOrigin("https://127.0.0.1:10443", true) || !ValidOrigin("https://[2001:db8::42]:443", false) {
		t.Fatal("valid explicit endpoints rejected")
	}
	in := Install{Node: "entry-a", Mode: "native", Controller: "https://control.test:9810",
		Fingerprint: strings.Repeat("f", 64), Version: "dev", Digest: strings.Repeat("a", 64)}
	expected := "native\n0\ndev\narm64\nentry-a\nhttps://control.test:9810\n" + in.Fingerprint + "\n\n\n0\n0\n"
	if in.journal("arm64") != identity.Hash(expected) {
		t.Fatal("legacy enrollment record changed")
	}
	in.KernelActions = "install,remove"
	in.RelayFront = true
	if in.journal("arm64") != identity.Hash(expected+"kernel-actions=install,remove\nallow-management-relays=1\n") {
		t.Fatal("opt-in changes were not journaled")
	}
	files := []Artifact{{Name: "SHA256SUMS", Size: 231, Digest: in.Digest}, {Name: "join-node.sh", Size: 341, Digest: strings.Repeat("b", 64)}}
	program, e := in.script("arm64", files)
	if e != nil || !strings.Contains(program, "--automated --offline") || strings.Contains(program, "#HA_") ||
		!strings.Contains(program, "--kernel-actions 'install,remove' --allow-management-relays") ||
		strings.Contains(program, "github.com") {
		t.Fatal("automatic installer lost its offline or authorization policy", e)
	}
	if shell, err := exec.LookPath("sh"); err == nil {
		cmd := exec.Command(shell, "-n")
		cmd.Stdin = strings.NewReader(program)
		if b, e := cmd.CombinedOutput(); e != nil {
			t.Fatal(e, string(b))
		}
	}
	for _, bad := range []Artifact{{Name: "private.db", Size: 42, Digest: in.Digest}, {Name: "join-node.sh", Size: -1, Digest: in.Digest},
		{Name: "install.sh", Size: 42, Digest: "not-a-digest"}, files[0]} {
		if _, e := in.script("arm64", append(files, bad)); e == nil {
			t.Fatal("accepted unapproved transfer")
		}
	}
	in.Node = "entry a"
	if _, e := in.script("arm64", files); e == nil {
		t.Fatal("invalid identifier allowed")
	}
}
func TestSSHAuthenticationInputs(t *testing.T) {
	_, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	pass := []byte("temporary test passphrase")
	encrypted, e := ssh.MarshalPrivateKeyWithPassphrase(key, "temporary", pass)
	if e != nil {
		t.Fatal(e)
	}
	plain, e := ssh.MarshalPrivateKey(key, "temporary")
	if e != nil {
		t.Fatal(e)
	}
	for _, v := range []Login{{PrivateKey: string(pem.EncodeToMemory(plain))},
		{PrivateKey: string(pem.EncodeToMemory(encrypted)), Passphrase: string(pass)},
		{Password: "generated-local-fixture"}} {
		if _, e := v.auth(); e != nil {
			t.Fatal(e)
		}
	}
	for _, v := range []Login{{}, {Password: "a", PrivateKey: "b"}, {PrivateKey: "invalid"},
		{PrivateKey: string(pem.EncodeToMemory(encrypted)), Passphrase: "wrong test input"}, {Password: "invalid\nvalue"}} {
		if _, e := v.auth(); e != errLogin {
			t.Fatal("login details were not rejected safely")
		}
	}
}

func TestAuthorizedRelayControllerAddress(t *testing.T) {
	const tcp = "tcp://[2001:db8::10]:19182"
	if ValidOrigin(tcp, true) || ValidNodeController(tcp, false) || !ValidNodeController(tcp, true) {
		t.Fatal("unexpected TCP authorization")
	}
	for _, s := range []string{"tcp://ix", "tcp://u:p@ix:1234", "tcp://ix:1234?q", "tcp://bad:1234/path", "tcp://example:0"} {
		if ValidNodeController(s, true) {
			t.Errorf("unsafe TCP controller address %s", s)
		}
	}
}
