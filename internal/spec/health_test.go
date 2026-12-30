package spec

import "testing"

func TestHealthPermissionBoundaries(t *testing.T) {
	for _, v := range []HealthEndpoint{{Kind: "https", Address: "45.244.171.3", Target: "https://status.customer.test:9443/ready"}, {Kind: "tcping", Target: "[2600:1234::3]:61234"}, {Kind: "ping", Target: "45.244.171.4"}} {
		if e := v.Validate(); e != nil {
			t.Fatal(v, e)
		}
	}
	for _, v := range []HealthEndpoint{
		{Kind: "https", Address: "45.244.171.3", Target: "https://status.customer.test:9443/a/../ready"},
		{Kind: "https", Address: "45.244.171.3", Target: "https://status.customer.test/%2F"},
		{Kind: "https", Address: "45.244.171.3", Target: "https://user@status.customer.test/request"},
		{Kind: "https", Address: "45.244.171.3", Target: "https://status.customer.test/?token=sample"},
		{Kind: "https", Address: "45.244.171.3", Target: "https://127.0.0.1/"},
		{Kind: "https", Address: "45.244.171.3", Target: "https://45.244.171.4/"},
		{Kind: "http", Address: "::ffff:127.0.0.1", Target: "http://example.test"},
		{Kind: "http", Address: "169.254.169.254", Target: "http://example.test"},
		{Kind: "http", Address: "45.244.171.3", Target: "http://example.test:0/"},
		{Kind: "tcping", Target: "45.244.171.3:443,80"},
		{Kind: "tcping", Target: "[::1]:80"}, {Kind: "tcping", Target: "[::ffff:45.244.171.3]:80"},
		{Kind: "ping", Target: "45.244.171.0/24"}, {Kind: "ping", Target: "*.customer.test"},
	} {
		if v.Validate() == nil {
			t.Fatal("unexpected permission", v)
		}
	}
	p := HealthPermission{Version: 1, Checks: []HealthEndpoint{{Kind: "ping", Target: "45.244.171.4"}}}
	p.Checks = append(p.Checks, p.Checks[0])
	if p.Validate() == nil {
		t.Fatal("duplicate checks accepted")
	}
}
