package spec

import (
	"net/netip"
	"testing"
)

func TestNodeSettingsValidation(t *testing.T) {
	p := 19001
	value := NodeSettings{
		ProbePort:  &p,
		TracePaths: []string{"abc@relay@[2001:db8::2]:34567", "abc@relay@edge.example.org:34567"},
		Ingress:    []string{"tcp/30400", "udp/30400"},
		WGPeers:    []string{"192.0.2.16", "2001:db8::/48"},
		Transports: []NodeTransport{{Name: "svc", Local: "[::1]:24000", Target: "example.test:443", Protocol: "both", Health: "tcp"}},
	}
	if e := value.Check(); e != nil || value.Empty() {
		t.Fatal(e)
	}
	if !value.AllowsTrace("abc", "relay", "[2001:db8::2]:34567") || value.AllowsTrace("abc", "other", "[2001:db8::2]:34567") || value.AllowsTrace("abc", "relay", "edge.example.org:34568") {
		t.Fatal("trace scope widened")
	}
	for endpoint, allowed := range map[string]bool{"2001:db8::12": true, "2001:db8:1::12": false, "192.0.2.16": true, "192.0.2.17": false} {
		if value.AllowsWG(netip.MustParseAddr(endpoint)) != allowed {
			t.Fatal(endpoint)
		}
	}
	low := 53
	for i, item := range []NodeSettings{
		{ProbePort: &low}, {TracePaths: []string{"*"}}, {NoTrace: true, TracePaths: value.TracePaths},
		{WGPeers: []string{"0.0.0.0/0"}}, {WGPeers: []string{"::/0"}}, {WGPeers: []string{"192.0.2.1/24"}},
		{Ingress: []string{"tcp/10001", "tcp/10001"}}, {Ingress: []string{"tcp/-1"}},
		{Transports: []NodeTransport{{Name: "svc", Local: "192.0.2.1:443", Target: "example.test:443", Protocol: "both"}}},
		{Transports: []NodeTransport{{Name: "svc", Local: "[::1]:24001", Target: "example.test:443", Protocol: "udp", Health: "tcp"}}},
		{Transports: append(value.Transports, value.Transports...)},
	} {
		if item.Check() == nil {
			t.Fatal("invalid settings accepted", i)
		}
	}
}
