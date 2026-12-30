//go:build !hopaxis_lite

package main

import (
	"context"
	"github.com/Loong1996/HopAxis/v2/internal/dnsupdate"
	"github.com/Loong1996/HopAxis/v2/internal/nativepack"
)

var version = "dev"

func main() {
	nativepack.Serve(nativepack.DNS, version, func(ctx context.Context, op dnsupdate.Operation) (any, error) {
		if op.Clear {
			return nil, dnsupdate.ClearMissing(ctx, op.Credential, op.Rule, op.Family, op.Addresses, op.Active)
		}
		return nil, dnsupdate.ApplySet(ctx, op.Credential, op.Rule, op.Family, op.Addresses)
	})
}
