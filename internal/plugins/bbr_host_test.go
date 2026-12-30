package plugins

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestPluginBBRHostSignatures(t *testing.T) {
	_, ed, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	instance := spec.PluginBBRHost + "native-" + strings.Repeat("a", 32)
	now := time.Now().UTC().Truncate(time.Second)
	for name, signer := range map[string]crypto.Signer{"ed": ed, "ec": ec, "rsa": r} {
		t.Run(name, func(t *testing.T) {
			der, err := x509.MarshalPKIXPublicKey(signer.Public())
			if err != nil {
				t.Fatal(err)
			}
			pin := identity.Hash(string(der))
			c := spec.PluginCommand{ID: "change", Node: "node", Action: spec.PluginApply, Expires: now.Add(time.Minute),
				BBRProbe: true, IncludeBackup: true, Target: &spec.BBRParameters{Algorithm: "bbr", Qdisc: "fq"},
				Approval: &spec.BBRApproval{Confirmed: true, Digest: Builtin().SHA256, KernelRequest: true,
					Expected: spec.BBRParameters{Algorithm: "cubic", Qdisc: "pfifo_fast"}}}
			if err := SignBBRHost(&c, instance, signer); err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(c)
			if err != nil {
				t.Fatal(err)
			}
			var decoded spec.PluginCommand
			if err := json.Unmarshal(data, &decoded); err != nil {
				t.Fatal(err)
			}
			if err := VerifyBBRHost(decoded, "node", pin, instance, now); err != nil {
				t.Fatal(err)
			}
			if VerifyBBRHost(c, "b", pin, instance, now) == nil || VerifyBBRHost(c, "node", strings.Repeat("0", 64), instance, now) == nil ||
				VerifyBBRHost(c, "node", pin, instance+"b", now) == nil || VerifyBBRHost(c, "node", pin, instance, c.Expires) == nil ||
				VerifyBBRHost(c, "node", pin, instance, now.Add(-time.Minute)) == nil {
				t.Fatal("mismatched trust or lifetime accepted")
			}
			for _, mutate := range []func(*spec.PluginCommand){
				func(v *spec.PluginCommand) { v.ID = "another" },
				func(v *spec.PluginCommand) { v.Target.Qdisc = "fq_codel" },
				func(v *spec.PluginCommand) { v.Approval.KernelRequest = false },
				func(v *spec.PluginCommand) { v.Approval.Expected.Algorithm = "reno" },
				func(v *spec.PluginCommand) { v.Host.Signature[0] ^= 1 },
				func(v *spec.PluginCommand) { v.Host.PublicKey[0] ^= 1 },
				func(v *spec.PluginCommand) { v.Expires = v.Expires.Add(time.Second) },
			} {
				var altered spec.PluginCommand
				if err := json.Unmarshal(data, &altered); err != nil {
					t.Fatal(err)
				}
				mutate(&altered)
				if VerifyBBRHost(altered, "node", pin, instance, now) == nil {
					t.Fatal("altered host command accepted")
				}
			}
			c.Action = spec.PluginInfo
			if SignBBRHost(&c, instance, signer) == nil {
				t.Fatal("signed a non-BBR command")
			}
		})
	}
}

func TestPluginBBRHostCapabilitiesAndRecovery(t *testing.T) {
	h := spec.PluginBBRHost + "docker-" + strings.Repeat("b", 32)
	if BBRHost([]string{spec.PluginBBRWrite}) != "" || BBRHost([]string{h}) != h {
		t.Fatal("unexpected host mode")
	}
	for _, drivers := range [][]string{{h, h}, {h, spec.PluginBBRUnavailable}, {h + "x"}, {spec.PluginBBRHost + "fake"}} {
		if BBRHost(drivers) != spec.PluginBBRUnavailable {
			t.Fatal("unsafe fallback", drivers)
		}
	}
	legacy := spec.BBRParameters{Algorithm: "cubic", Qdisc: "pfifo_fast"}
	if !ValidBBRBaseline(legacy) || ValidBBR(legacy) || ValidateAction(spec.PluginRestore, &legacy) != nil ||
		ValidateAction(spec.PluginPlan, &legacy) == nil || ValidateAction(spec.PluginApply, &legacy) == nil {
		t.Fatal("invalid queue policy")
	}
}
