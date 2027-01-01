package observe

import (
	"context"
	"net/netip"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type measurementResolver struct {
	requested []string
	values    []netip.Addr
}

func (r *measurementResolver) LookupNetIP(ctx context.Context, family, host string) ([]netip.Addr, error) {
	r.requested = append(r.requested, family+"/"+host)
	return r.values, ctx.Err()
}

func TestMeasurementDNSBinding(t *testing.T) {
	t.Setenv("HOPAXIS_OBSERVE_TRACE", "auto")
	allowed := "198.51.100.73"
	resolver := &measurementResolver{values: []netip.Addr{netip.MustParseAddr("2001:db8::3"), netip.MustParseAddr("169.254.169.254"), netip.MustParseAddr("198.51.100.74"), netip.MustParseAddr(allowed)}}
	c := spec.ProbeCommand{ID: "review", Kind: "mtr", ListenerID: "src", Endpoint: "ix.example.test:33000", Trace: &spec.TraceBinding{Generation: 2, Operation: "op", Node: "ix", Listener: "dst", Addresses: allowed}}
	assignment := spec.Assignment{Generation: 2, Operation: "op", Listeners: []spec.Listener{{ID: "src", NodeID: "a", Role: "entry", Target: c.Endpoint}}}
	ctx := t.Context()
	addr, err := traceTargetContext(ctx, c, "a", assignment, resolver)
	if err != nil || addr.String() != allowed {
		t.Fatal("unverified or wrong family", addr, err)
	}
	v6, e := verifiedAddress(ctx, resolver, "ix.example.test", "ipv6", "2001:db8::3,"+allowed, false)
	if e != nil || v6.String() != "2001:db8::3" || resolver.requested[1] != "ip6/ix.example.test" {
		t.Fatal(v6, e, resolver.requested)
	}
	for _, endpoint := range []string{"other.test:33000", "ix.example.test:80", "127.0.0.1:33000"} {
		changed := c
		changed.Endpoint = endpoint
		if _, e = traceTargetContext(ctx, changed, "a", assignment, resolver); e == nil {
			t.Fatal("endpoint substitution", endpoint)
		}
	}
	c.Trace.Addresses = ""
	if _, e = traceTargetContext(ctx, c, "a", assignment, resolver); e == nil || len(resolver.requested) != 2 {
		t.Fatal("unapproved DNS lookup", resolver.requested)
	}
	c.Trace.Addresses = allowed
	resolver.values = resolver.values[:3]
	if _, e = traceTargetContext(ctx, c, "a", assignment, resolver); e == nil {
		t.Fatal("rebound name was allowed")
	}
	for _, invalid := range []string{"169.254.169.254", "::ffff:198.51.100.73", "::1", "127.0.0.1", "0.0.0.0", "fe80::1", "224.0.0.1"} {
		if _, e := verifiedAddress(ctx, resolver, invalid, "", invalid, false); e == nil {
			t.Fatal("unsafe address", invalid)
		}
	}
	if _, e := verifiedAddress(ctx, resolver, "ix.example.test", "ipv4", strings.Repeat("198.51.100.74,", 33), false); e == nil {
		t.Fatal("oversize proof")
	}
}
