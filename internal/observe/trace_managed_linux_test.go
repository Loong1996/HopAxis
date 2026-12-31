package observe

import (
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestBuiltinTraceLoopback(t *testing.T) {
	for _, ip := range []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.IPv6Loopback()} {
		addr, end, e := managedEcho(t.Context(), ip, 1, 500*time.Millisecond)
		if e != nil {
			t.Skipf("unprivileged ICMP not allowed on this runner: %v", e)
		}
		if !end || addr != ip {
			t.Fatalf("expected an echo reply from the local fixture, got %v", addr)
		}
		for _, kind := range []string{"traceroute", "mtr"} {
			v := managedTrace(t.Context(), "check", kind, ip)
			if v.Status != "done" || !strings.Contains(v.Output, ip.String()) || !strings.Contains(v.Output, " 0%") || len(v.Output) > 8192 {
				t.Fatal(v)
			}
		}
	}
}
