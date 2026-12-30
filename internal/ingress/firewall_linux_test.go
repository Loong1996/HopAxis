package ingress

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/geodata"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The fixture creates both this marker and a private network namespace inside
// a disposable, offline Debian guest. Never touch the initial namespace.
func TestIsolatedIngressBackend(t *testing.T) {
	if os.Getenv("HOPAXIS_LAB_INGRESS") != "netns-only" {
		t.Skip("requires the offline Debian isolation fixture")
	}
	current, e := os.Stat("/proc/self/ns/net")
	ns, e1 := os.Stat("/run/netns/ingress-a")
	initial, e2 := os.Stat("/proc/1/ns/net")
	if _, e3 := os.Stat("/run/ingress-lab-only"); e != nil || e1 != nil || e2 != nil || e3 != nil || !os.SameFile(ns, current) || os.SameFile(initial, current) {
		t.Fatal("lab namespace required")
	}
	db, e := geodata.Builtin()
	if e != nil {
		t.Fatal(e)
	}
	for _, backend := range []string{"nft", "iptables"} {
		t.Run(backend, func(t *testing.T) {
			if !slices.Contains(Available(), backend) {
				t.Fatal("tools unavailable")
			}
			p := spec.IngressPolicy{Backend: backend, Digest: geodata.BuiltinDigest, Mainland: true, Add: []string{"192.0.2.42/32", "2001:db8::3/128"}, Rules: []spec.IngressRule{
				{Bind: "0.0.0.0", Protocol: "tcp", Port: 30901, Mode: "filter"},
				{Bind: "::", Protocol: "tcp", Port: 30902, Mode: "filter"},
				{Bind: "192.0.2.5", Protocol: "udp", Port: 30903, Mode: "deny"},
				{Bind: "2001:db8::5", Protocol: "udp", Port: 30904, Mode: "deny"},
			}}
			sets, e := Networks(db, p)
			if e != nil {
				t.Fatal(e)
			}
			h, e := NewHandle(p)
			if e != nil {
				t.Fatal(e)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			defer func() {
				if e := h.Close(ctx); e != nil {
					t.Fatal(e)
				}
			}()

			start := time.Now()
			if e = h.install(func(name, input string, args ...string) (string, error) {
				command := exec.CommandContext(ctx, program(name), args...)
				command.Stdin = strings.NewReader(input)
				raw, e := command.CombinedOutput()
				value := string(raw)
				if e != nil {
					t.Logf("namespace diagnostics %.500s", raw)
				}
				if e != nil {
					t.Log("stage", name, args)
				}
				return value, e
			}, p, sets); e != nil {
				t.Fatal(e)
			}
			t.Log("loaded", len(sets.IPv4), len(sets.IPv6), time.Since(start))
			if e = h.Renew(ctx); e != nil {
				t.Fatal(e)
			}
			if e = h.Close(ctx); e != nil {
				t.Fatal(e)
			}
		})
	}
}
