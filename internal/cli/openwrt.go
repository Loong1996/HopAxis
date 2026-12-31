//go:build !hopaxis_lite && (linux || darwin)

package cli

import (
	"context"
	"flag"
	"os"

	"github.com/Loong1996/HopAxis/v2/internal/node"
	"github.com/Loong1996/HopAxis/v2/internal/openwrt"
)

func openWrt(ctx context.Context, version string, args []string) error {
	return openwrt.Command(ctx, args, os.Stdin, os.Stdout, openwrt.Node{
		Start: func(ctx context.Context, flags []string) error {
			// The firmware owns this Node through opkg. A data-directory
			// replacement would bypass the device's package lifecycle.
			flags = append(flags, "--allow-updates=false")
			return runWorker(ctx, version, "node", flag.NewFlagSet("node", flag.ContinueOnError), flags)
		},
		Heartbeat: func(dir, id, pin string) string {
			phase, _ := node.CheckLocal(dir, node.LocalCheck{ID: id, Fingerprint: pin})
			return phase
		},
	})
}
