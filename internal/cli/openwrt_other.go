//go:build hopaxis_lite || (!linux && !darwin)

package cli

import (
	"context"
	"errors"
)

func openWrt(context.Context, string, []string) error {
	return errors.New("OpenWrt 需要标准版 Linux 节点")
}
