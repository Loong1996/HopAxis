//go:build hopaxis_lite

package dnsupdate

import (
	"context"
	"github.com/Loong1996/HopAxis/v2/internal/nativepack"
	"net/netip"
)

func Apply(ctx context.Context, c Credential, r Rule, ip netip.Addr) error {
	return ApplySet(ctx, c, r, r.Family, []netip.Addr{ip})
}
func ApplySet(ctx context.Context, c Credential, r Rule, family string, ips []netip.Addr) error {
	return nativepack.Call(ctx, nativepack.DNS, Operation{Credential: c, Rule: r, Family: family, Addresses: ips}, nil)
}
func ClearMissing(ctx context.Context, c Credential, r Rule, family string, expected, active []netip.Addr) error {
	return nativepack.Call(ctx, nativepack.DNS, Operation{Credential: c, Rule: r, Family: family, Addresses: expected, Clear: true, Active: active}, nil)
}
