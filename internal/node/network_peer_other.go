//go:build !linux

package node

import (
	"net"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func networkPeer(net.Conn) (uint32, bool)                                    { return 0, false }
func ownsListeners(uint32, []spec.FirewallRule, map[string]driver.Gate) bool { return false }
