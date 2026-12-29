package cli

import (
	"reflect"
	"strings"
	"testing"

	"realmctl/internal/model"
	"realmctl/internal/ops"
)

func TestRuleShortForm(t *testing.T) {
	for _, tc := range []struct{ target, full string }{
		{"10.0.0.2", "10.0.0.2:443"},
		{"example.org:8443", "example.org:8443"},
		{"[2001:db8::1]", "[2001:db8::1]:443"},
		{"[2001:db8::1]:8443", "[2001:db8::1]:8443"},
	} {
		flags := []string{"--name", "入口", "--udp=false", "--remark", "测试"}
		short, err := ruleInput(append([]string{"443", tc.target}, flags...))
		if err != nil {
			t.Fatal(err)
		}
		full, err := ruleInput(append([]string{"--listen", "0.0.0.0:443", "--remote", tc.full}, flags...))
		if err != nil || !reflect.DeepEqual(short, full) {
			t.Fatalf("%s: got %+v, want %+v (%v)", tc.target, short, full, err)
		}
	}
	for _, args := range []string{"443", "443 2001:db8::1:80", "0 host", "65536 example.org", "443 host:0", "443 host:123 456", "443 host --remote other:443", "--listen 0.0.0.0:443"} {
		if _, err := ruleInput(strings.Fields(args)); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	in, err := ruleInput([]string{"22", "10.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ops.AddRule(&model.State{}, in); err == nil {
		t.Fatal("accepted reserved SSH port")
	}
}

func TestSourceShortForm(t *testing.T) {
	for value, want := range map[string]string{
		"203.0.113.8": "ip", "[2001:db8::1]": "ip", "192.0.2.0/24": "cidr",
		"2001:db8::/32": "cidr", "home.example.org": "domain", "0.0.0.0/0": "cidr",
	} {
		if got := sourceKind(value); got != want {
			t.Errorf("sourceKind(%q) = %q, want %q", value, got, want)
		}
	}
	for _, value := range []string{"300.0.0.1", "192.0.2.0/33", "home.example.org:8080"} {
		if _, err := ops.AddAllow(&model.State{}, ops.AllowIn{Kind: sourceKind(value), Value: value}); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
}
