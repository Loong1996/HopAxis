//go:build hopaxis_lite

package notify

import (
	"context"
	"github.com/Loong1996/HopAxis/v2/internal/nativepack"
)

func (t Target) Deliver(ctx context.Context, subject, msg string) error {
	if e := t.Validate(); e != nil {
		return e
	}
	return nativepack.Call(ctx, nativepack.Notifications, Delivery{t, subject, msg}, nil)
}
