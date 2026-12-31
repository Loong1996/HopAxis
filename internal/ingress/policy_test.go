package ingress

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/geodata"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func testPolicy(t *testing.T) (spec.IngressPolicy, []spec.Listener) {
	t.Helper()
	listeners := []spec.Listener{
		{NodeID: "edge", ID: "active", ServiceID: "ok", Role: "entry", Driver: "native", Protocol: "both", Port: 30400, Bind: "198.18.0.1"},
		{NodeID: "edge", ID: "mgmt", ServiceID: "ok", Role: "entry", Driver: "native", Protocol: "tcp", Port: 19443, Bind: "::"},
		{NodeID: "edge", ID: "ssh", ServiceID: "ssh", Role: "entry", Driver: "native", Protocol: "tcp", Port: 22, Bind: "::"},
		{NodeID: "edge", ID: "internal", ServiceID: "other", Role: "transit", Driver: "native", Protocol: "tcp", Port: 30888, Bind: "0.0.0.0"},
		{NodeID: "other", ID: "other", ServiceID: "other", Role: "entry", Driver: "native", Protocol: "tcp", Port: 30888, Bind: "0.0.0.0"},
	}
	rules := Options("edge", listeners)
	if len(rules) != 3 {
		t.Fatal("unbound or missing listener", rules)
	}
	rules[0].Mode, rules[1].Mode, rules[2].Mode = "filter", "deny", "open"
	return spec.IngressPolicy{Backend: "nft", Digest: geodata.BuiltinDigest, Rules: rules, Add: []string{"198.18.0.1/32"}}, listeners
}

func TestIngressScopeAndManagement(t *testing.T) {
	p, ls := testPolicy(t)
	if e := Authorize("edge", ls, p); e != nil {
		t.Fatal(e)
	}
	ports, e := PortScope("tcp/30400,udp/30400,tcp/19443")
	if e != nil {
		t.Fatal(e)
	}
	blocked := map[int]bool{19443: true}
	if e = WithinScope(ports, blocked, p); e != nil {
		t.Fatal("open port should have no effect", e)
	}
	p.Rules[2].Mode = "deny"
	if WithinScope(ports, blocked, p) == nil {
		t.Fatal("management policy accepted")
	}
	p.Rules[2].Mode = "open"
	delete(ports, "udp/30400")
	if WithinScope(ports, blocked, p) == nil {
		t.Fatal("unapproved UDP")
	}
	ls[0].ID = "new"
	if Authorize("edge", ls, p) == nil {
		t.Fatal("adopted an old grant")
	}
	for _, bad := range []string{"", "tcp/22", "tcp/2222", "tcp/9800", "udp/9800", "tcp/9810", "tcp/65536", "tcp/03333", "tcp/3333;echo", "tcp/3333,tcp/3333", "all/1111"} {
		if _, e := PortScope(bad); e == nil {
			t.Error(bad)
		}
	}
}
func TestIngressBoundedScripts(t *testing.T) {
	p, _ := testPolicy(t)
	db, e := geodata.Builtin()
	if e != nil {
		t.Fatal(e)
	}
	sets, e := Networks(db, p)
	if e != nil {
		t.Fatal(e)
	}
	for _, backend := range []string{"nft", "iptables"} {
		p.Backend = backend
		h, e := NewHandle(p)
		if e != nil {
			t.Fatal(e)
		}
		if !h.V4 || h.V6 || !slices.Equal(h.Ports, []int{30400}) {
			t.Fatal("outside scope", h)
		}
		var executed []string
		run := func(name, input string, args ...string) (string, error) {
			executed = append(executed, name+" "+strings.Join(args, " ")+"\n"+input)
			switch name {
			case "ipset":
				return h.Name + "4\n" + h.Name + "L\nFOREIGN\n", nil
			case "nft":
				return "table inet " + h.Name + "\ntable inet foreign\n", nil
			}
			return "", nil
		}
		if e = h.install(run, p, sets); e != nil {
			t.Fatal(e)
		}
		if e = h.remove(run); e != nil {
			t.Fatal(e)
		}
		script := strings.Join(executed, "\n")
		for _, forbidden := range []string{"19443", "foreign", "FOREIGN", "flush ruleset", "-F INPUT", "-F FORWARD", "-X INPUT", "-P INPUT", "ip6tables", " -j ACCEPT"} {
			if strings.Contains(script, forbidden) {
				t.Errorf("forbidden %s %s", forbidden, script)
			}
		}
		for _, required := range []string{"198.18.0.1", "30400", "timeout 60"} {
			if !strings.Contains(script, required) {
				t.Errorf("missing %s %s", required, script)
			}
		}
		if backend == "iptables" && (!strings.Contains(script, "--noflush") || !strings.Contains(script, "--test")) {
			t.Fatal(script)
		}
		if backend == "nft" && !strings.Contains(script, "--check") {
			t.Fatal(script)
		}
		attempts := 0
		if e = h.install(func(name, input string, args ...string) (string, error) {
			attempts++
			return "", errors.New("failed validation")
		}, p, sets); e == nil || attempts != 1 {
			t.Fatal("continued after failed stage")
		}
		h.Name = "INPUT"
		if h.Close(context.Background()) == nil {
			t.Fatal("malformed marker")
		}
	}
	p.Rules[0].Bind = "::1; flush ruleset"
	if _, e := NewHandle(p); e == nil {
		t.Fatal("invalid address accepted")
	}
}
