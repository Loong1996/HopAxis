//go:build !hopaxis_lite

package main

import (
	"context"
	"github.com/Loong1996/HopAxis/v2/internal/nativepack"
	"github.com/Loong1996/HopAxis/v2/internal/notify"
)

var version = "dev"

func main() {
	nativepack.Serve(nativepack.Notifications, version, func(ctx context.Context, op notify.Delivery) (any, error) {
		return nil, op.Target.Deliver(ctx, op.Subject, op.Message)
	})
}
