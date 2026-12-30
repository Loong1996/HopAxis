package access

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Each family owns its last complete nonempty answer. A/AAAA are queried
// separately: a successful A must not evict AAAA during a resolver outage.
type Family struct {
	IPs     []string `json:"ips,omitempty"`
	Success int64    `json:"success,omitempty"`
	Error   string   `json:"error,omitempty"`
	Absent  bool     `json:"absent,omitempty"`
}
type Record struct {
	IPv4    Family `json:"ipv4"`
	IPv6    Family `json:"ipv6"`
	Checked int64  `json:"checked,omitempty"`
}
type Cache map[string]Record
type Resolver interface {
	LookupNetIP(context.Context, string, string) ([]netip.Addr, error)
}

func (cache Cache) For(names []string, gen int64) *spec.AccessDNS {
	if len(names) == 0 {
		return nil
	}
	out := &spec.AccessDNS{Generation: gen, Answers: make(map[string]spec.AccessAnswer, len(names))}
	for _, s := range names {
		r := cache[s]
		out.Answers[s] = spec.AccessAnswer{IPv4: r.IPv4.IPs, IPv6: r.IPv6.IPs, NoA: r.IPv4.Absent, NoAAAA: r.IPv6.Absent}
	}
	return out
}

func lookup(ctx context.Context, resolver Resolver, network, host string) ([]string, string) {
	addresses, err := resolver.LookupNetIP(ctx, network, host+".")
	if err != nil {
		var dns *net.DNSError
		switch {
		case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &dns) && dns.IsTimeout:
			return nil, "timeout"
		case errors.As(err, &dns) && dns.IsNotFound:
			return nil, "empty"
		default:
			return nil, "failed"
		}
	}
	if len(addresses) == 0 {
		return nil, "empty"
	}
	ips := make([]string, 0, min(len(addresses), MaxFamily))
	for _, addr := range addresses {
		if network == "ip4" {
			addr = addr.Unmap()
		}
		if !GoodIP(addr) || addr.Is4() != (network == "ip4") {
			return nil, "invalid"
		}
		ips = append(ips, addr.String())
	}
	slices.Sort(ips)
	ips = slices.Compact(ips)
	if len(ips) > MaxFamily {
		return nil, "overflow"
	}
	return ips, ""
}

func (old Family) update(ips []string, reason string, sibling bool, stamp int64) Family {
	if reason == "" {
		return Family{IPs: ips, Success: stamp}
	}
	// Only a complete sibling answer plus a definitive empty result can
	// establish absence. Never discard a previous good address on NODATA.
	if len(old.IPs) == 0 && reason == "empty" && sibling {
		return Family{Absent: true}
	}
	// A past negative answer is not a last-known-good address. A later
	// transport failure must not suppress an unresolved deny condition.
	old.Absent = false
	old.Error = reason
	return old
}

func (old Record) Refresh(ctx context.Context, resolver Resolver, name string, now time.Time) Record {
	var v4 []string
	var e4 string
	done := make(chan struct{})
	go func() { defer close(done); v4, e4 = lookup(ctx, resolver, "ip4", name) }()
	v6, e6 := lookup(ctx, resolver, "ip6", name)
	<-done
	stamp := now.Unix()
	return Record{Checked: stamp, IPv4: old.IPv4.update(v4, e4, e6 == "", stamp), IPv6: old.IPv6.update(v6, e6, e4 == "", stamp)}
}
