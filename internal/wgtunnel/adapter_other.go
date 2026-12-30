//go:build !linux

package wgtunnel

import (
	"errors"
	"golang.zx2c4.com/wireguard/conn"
)

func FXWGStatus() string  { return "unsupported" }
func FXWGAvailable() bool { return false }
func newFXWGBind([4]uint32) (conn.Bind, error) {
	return nil, errors.New("ForwardxWG 独立组件只支持已授权 Linux 节点")
}

func MimicStatus() string { return "unsupported" }
func newMimicBind(p Profile) (conn.Bind, error) {
	return nil, errors.New("Mimic 需要获授权的 Linux 节点")
}
