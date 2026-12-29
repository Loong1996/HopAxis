//go:build !linux

package driver

import (
	"context"
	"errors"
	"net"
)

func hasTFO() bool { return false }
func fastListen(context.Context, string, string) (*net.TCPListener, error) {
	return nil, errors.New("TCP Fast Open requires Linux")
}
